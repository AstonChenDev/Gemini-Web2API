package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

// TestModelLimitsSettings 从管理路由测试单次保存、重启恢复、鉴权以及无效提交不影响现有设置。
func TestModelLimitsSettings(t *testing.T) {
	const key = "MODEL_GENERATION_LIMITS"
	t.Setenv(key, "")
	t.Setenv("ADMIN_AUTH_ENABLED", "false")
	path := filepath.Join(t.TempDir(), ".env")
	var applied []config.Config
	settings := NewSettings(path, config.Load(), func(cfg config.Config) { applied = append(applied, cfg) })
	router := gin.New()
	Mount(router, Deps{Settings: settings})
	request := func(method, body string, status int) ServiceConfig {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1/api/config", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		if status == http.StatusForbidden {
			r.Header.Set("Origin", "https://other.invalid")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != status {
			t.Fatalf("HTTP %d，预期 %d", rec.Code, status)
		}
		var view ServiceConfig
		if status == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
		}
		return view
	}
	const neon, legacyNeon = "gemini-neon", "gemini-4-neon"
	if request("GET", "", 200).ModelGenerationLimits[neon].FirstTextTimeout != 180 {
		t.Fatal("未返回默认模型策略")
	}
	const body = `{"model_generation_limits":{"gemini-4-neon":{"first_event_timeout":0,"first_text_timeout":91,"stream_idle_timeout":46,"max_account_switches":1,"max_regenerations":0},"other":{"first_text_timeout":31}}}`
	request("PUT", body, http.StatusForbidden)
	view := request("PUT", body, 200)
	limits := view.ModelGenerationLimits[legacyNeon]
	if view.RestartRequired || len(applied) != 1 || !reflect.DeepEqual(view.ModelGenerationLimits, applied[0].ModelGenerationLimits) ||
		limits.FirstEventTimeout == nil || *limits.FirstEventTimeout != 0 || limits.FirstTextTimeout != 91 || limits.StreamIdleTimeout != 46 ||
		limits.MaxAccountSwitches == nil || *limits.MaxAccountSwitches != 1 || limits.MaxRegenerations == nil || *limits.MaxRegenerations != 0 ||
		view.ModelGenerationLimits["other"].FirstEventTimeout != nil {
		t.Fatal("零值、继承或即时应用错误")
	}
	checkDisk := func(expected ServiceConfig) {
		t.Helper()
		env, err := godotenv.Read(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, env[key])
		if !reflect.DeepEqual(config.Load().ModelGenerationLimits, expected.ModelGenerationLimits) {
			t.Fatal("重读 .env 后的策略与管理端不一致")
		}
	}
	checkDisk(view)
	for _, invalid := range []string{`null`, `[]`, `{"bad id":{}}`, `{"other":{"max_regenerations":-1}}`, `{"other":{"unknown":42}}`} {
		request("PUT", `{"model_generation_limits":`+invalid+`,"log_level":"warn"}`, 400)
	}
	if len(applied) != 1 || !reflect.DeepEqual(view, request("GET", "", 200)) {
		t.Fatal("校验失败时错误应用了部分改动")
	}
	checkDisk(view)
	if !reflect.DeepEqual(request("PUT", `{"log_level":"warn"}`, 200).ModelGenerationLimits, view.ModelGenerationLimits) {
		t.Fatal("保存无关配置覆盖了模型策略")
	}
	cleared := request("PUT", `{"model_generation_limits":{}}`, 200)
	if cleared.ModelGenerationLimits == nil || len(cleared.ModelGenerationLimits) != 0 || len(applied) != 3 {
		t.Fatal("清空规则未立即恢复全局配置")
	}
	checkDisk(cleared)
}

func TestModelLimitsUnwritableOrLocked(t *testing.T) {
	const key = "MODEL_GENERATION_LIMITS"
	t.Setenv(key, "")
	for _, locked := range []bool{true, false} {
		cfg := config.Load()
		path := t.TempDir() // 以目录模拟无法写入的配置文件
		if locked {
			path = filepath.Join(path, ".env")
			cfg.Locked = map[string]string{key: "env"}
		}
		settings := NewSettings(path, cfg, func(config.Config) { t.Fatal("保存失败仍应用配置") })
		if err := settings.Update(ConfigUpdate{ModelGenerationLimits: json.RawMessage(`{}`)}); err == nil {
			t.Fatal("应拒绝此次修改")
		}
		if len(settings.View().ModelGenerationLimits) != 1 {
			t.Fatal("失败时丢失了原配置")
		}
		if _, err := os.Stat(path); locked && !os.IsNotExist(err) {
			t.Fatal("环境变量锁定时不应写文件")
		}
	}
}

// 并发保存必须按落盘顺序应用，较早的慢回调不能覆盖后来已生效的策略。
func TestModelLimitsConcurrentUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	started, resume := make(chan struct{}), make(chan struct{})
	applied := make(chan int, 2)
	results := make(chan error, 2)
	settings := NewSettings(path, config.Load(), func(c config.Config) {
		next := c.ModelGenerationLimits["test"].FirstTextTimeout
		if next == 1 {
			close(started)
			<-resume
		}
		applied <- next
	})
	save := func(raw string) {
		results <- settings.Update(ConfigUpdate{ModelGenerationLimits: json.RawMessage(raw)})
	}
	go save(`{"test":{"first_text_timeout":1}}`)
	select {
	case <-started:
	case err := <-results:
		t.Fatalf("未应用第一条策略：%v", err)
	}
	go save(`{"test":{"first_text_timeout":2}}`)
	select {
	case <-applied:
		close(resume)
		t.Fatal("第二次保存越过了正在执行的应用回调")
	case <-time.After(30 * time.Millisecond):
		close(resume)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if <-applied != 1 || <-applied != 2 || settings.View().ModelGenerationLimits["test"].FirstTextTimeout != 2 {
		t.Fatal("应用顺序与保存顺序不一致")
	}
}
