package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
	"github.com/Mag1cFall/Gemini-Web2API/internal/requestdb"
	"github.com/gin-gonic/gin"
)

func TestBusyGenerationReturnsHTTP503(t *testing.T) {
	// 空目标模型可测试账号槽调度，无需从官网初始化目录。
	mapping := config.ModelAliases()
	config.SetModelMapping(map[string]string{"capacity-test": ""})
	t.Cleanup(func() { config.SetModelMapping(mapping) })
	keepalive := nonstreamKeepalive.Load()
	nonstreamKeepalive.Store(true)
	t.Cleanup(func() { nonstreamKeepalive.Store(keepalive) })

	pool := balancer.NewAccountPool(time.Minute, time.Minute)
	client, err := gemini.NewClient(gemini.AccountSource{ID: "test-account", Concurrency: 1, DisableTelemetry: true}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	pool.Add(client, "test-account")
	release, ok := client.TryAcquireRequest()
	if !ok {
		t.Fatal("cannot occupy the only request slot")
	}
	t.Cleanup(func() {
		if release != nil {
			release()
		}
	})

	store, err := requestdb.Open(filepath.Join(t.TempDir(), "requests.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	router := gin.New()
	router.Use(RequestMiddleware(store))
	router.POST("/v1/chat/completions", ChatCompletionHandler(pool))
	router.POST("/v1/messages", ClaudeMessagesHandler(pool))
	router.POST("/v1/responses", ResponsesHandler(pool, store))
	router.POST("/v1beta/models/*action", GeminiRouterHandler(pool, store))
	router.POST("/v1beta/interactions", InteractionsHandler(pool, store))
	router.POST("/v1/videos", func(c *gin.Context) {
		startOpenAIVideo(c, pool, store, videoJob{model: "capacity-test"}, "")
	})

	cases := []struct {
		name, path, body string
	}{
		{"OpenAI", "/v1/chat/completions", `{"model":"capacity-test","messages":[{"role":"user","content":"hello"}]}`},
		{"OpenAI stream", "/v1/chat/completions", `{"model":"capacity-test","stream":true,"messages":[{"role":"user","content":"hello"}]}`},
		{"Claude stream", "/v1/messages", `{"model":"capacity-test","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`},
		{"Gemini stream", "/v1beta/models/capacity-test:streamGenerateContent?alt=sse", `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`},
		{"Responses background", "/v1/responses", `{"model":"capacity-test","input":"hello","background":true}`},
		{"Responses background stream", "/v1/responses", `{"model":"capacity-test","input":"hello","background":true,"stream":true}`},
		{"Interactions background", "/v1beta/interactions", `{"model":"capacity-test","input":"hello","background":true}`},
		{"Interactions background stream", "/v1beta/interactions", `{"model":"capacity-test","input":"hello","background":true,"stream":true}`},
		{"Video background", "/v1/videos", `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)

			body := res.Body.String()
			if res.Code != http.StatusServiceUnavailable || !json.Valid(res.Body.Bytes()) || !strings.Contains(body, "Insufficient capacity") {
				t.Fatalf("got %d %s, want a JSON 503 capacity error", res.Code, body)
			}
			if got := client.Pending(); got != 1 {
				t.Fatalf("request slot count = %d, want 1", got)
			}
		})
	}

	release()
	release = nil
	t.Run("cooldown does not delay admission", func(t *testing.T) {
		pool.RestoreCooldowns([]balancer.Cooldown{{Account: "test-account", Until: time.Now().Add(30 * time.Second), Reason: "rate_limited"}})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(cases[0].body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), "Insufficient capacity") {
			t.Fatalf("got %d %s, want a 503 capacity error during cooldown", res.Code, res.Body.String())
		}
		seconds, err := strconv.Atoi(res.Header().Get("Retry-After"))
		if err != nil || seconds < 29 || seconds > 30 {
			t.Fatalf("Retry-After = %q, want the remaining cooldown", res.Header().Get("Retry-After"))
		}
	})

	now := time.Now()
	report, err := store.Usage(t.Context(), requestdb.UsageQuery{
		From: now.Add(-time.Minute), To: now.Add(time.Minute), Bucket: time.Minute, Location: time.Local,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := int64(len(cases) + 1)
	if report.Totals.Requests != want || report.Totals.CapacityRejected != want || report.Totals.Failed != 0 {
		t.Fatalf("saturation statistics = %+v, want %d capacity rejections and no ordinary failures", report.Totals, want)
	}
}

func TestGenerationUsesReservedSlotAndReleasesIt(t *testing.T) {
	pool := balancer.NewAccountPool(time.Minute, time.Minute)
	client, err := gemini.NewClient(gemini.AccountSource{ID: "test-account", Concurrency: 1, DisableTelemetry: true}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	pool.Add(client, "test-account")
	start, err := startGeneration(t.Context(), pool, "", sessionCreate, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(start.close)
	if got := client.Pending(); got != 1 {
		t.Fatalf("reserved slots = %d, want 1", got)
	}
	ctx := context.WithValue(t.Context(), generationStartKey{}, start)
	_, accountID, err := runGeneration(ctx, pool, "", sessionCreate, "", "test", generationMedia{}, gemini.ThinkingLow, ToolBridge{}, nil, nil, nil)
	// 未初始化的测试账号在解析模型时返回 404。若重新抢槽，会先返回容量不足。
	if upstreamStatus(err) != http.StatusNotFound || accountID != "test-account" {
		t.Fatalf("got account %q and error %v, want the reserved account's model error", accountID, err)
	}
	if got := client.Pending(); got != 0 {
		t.Fatalf("request slots after failure = %d, want 0", got)
	}
}

// TestLocalExclusiveCapacity 本机工具独占跨客户端替换保留，普通对话仍可使用其他空闲槽。
func TestLocalExclusiveCapacity(t *testing.T) {
	const local = "gemini-neon-task-local"
	const chat = "gemini-neon"
	models := []gemini.Model{{ID: chat}, {ID: local, Feature: gemini.FeatureTask, CustomAppID: "app-test"}}
	pool := balancer.NewAccountPool(time.Minute, time.Minute)
	client := newClientWithModelSlots(t, "one", models, 2)
	pool.Add(client, "one")
	reserve := func(model string) *generationStart {
		t.Helper()
		start, err := startGeneration(t.Context(), pool, "", sessionCreate, model)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(start.close)
		return start
	}
	first := reserve(local)
	if !first.localExclusive || !pool.LocalBusy("one") {
		t.Fatal("本机工具请求未独占账号")
	}
	checkBusy := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if start, err := startGeneration(ctx, pool, "", sessionCreate, local); !errors.Is(err, balancer.ErrNoRequestSlot) {
			if start != nil {
				start.close()
			}
			t.Fatalf("本机工具独占中，预期立即拒绝，实际错误 %v", err)
		}
	}
	checkBusy()
	normal := reserve(chat)
	if normal.localExclusive || client.Pending() != 2 {
		t.Fatal("普通对话未使用剩余请求槽")
	}
	normal.close()
	replacement := newClientWithModelSlots(t, "one", models, 2)
	pool.SetClient("one", replacement)
	checkBusy()
	first.close()
	if pool.LocalBusy("one") || client.Pending() != 0 {
		t.Fatal("未释放原请求槽或本机工具独占标记")
	}
	reserve(local).close()
	if pool.LocalBusy("one") || replacement.Pending() != 0 {
		t.Fatal("替换后的客户端未释放本机工具请求槽")
	}
}

// TestKnownAliasesShareCatalogAndCooldown 验证无历史目录时的公开别名、账号计数和冷却。
func TestKnownAliasesShareCatalogAndCooldown(t *testing.T) {
	pool := balancer.NewAccountPool(time.Minute, time.Minute)
	const old, current = "gemini-4-neon", "gemini-neon"
	pool.Add(newClientWithModels(t, "new", []gemini.Model{{ID: current}}), "new")
	assertCatalog := func(accounts int) {
		t.Helper()
		counts := make(map[string]int)
		for _, model := range Catalog(pool) {
			if model.ID != old && model.ID != current {
				continue
			}
			counts[model.ID]++
			if model.AccountCount != accounts || (accounts == 1 && model.ID == old && model.AliasOf != current) {
				t.Fatalf("模型目录不一致: %+v", model)
			}
		}
		if counts[old] != 1 || counts[current] != 1 {
			t.Fatalf("别名缺失或重复: %v", counts)
		}
	}
	assertCatalog(1)
	pool.Add(newClientWithModels(t, "stale", []gemini.Model{{ID: old}}), "stale")
	assertCatalog(2)
	pool.SetModelAccounts(map[string][]string{old: {"stale"}, current: {"new"}})
	for _, id := range []string{old, current} {
		start, err := startGeneration(t.Context(), pool, "", sessionCreate, id)
		if err != nil {
			t.Fatal(err)
		}
		start.close()
		if start.accountID != "new" {
			t.Fatalf("%s 未优先使用当前 ID 的绑定: %s", id, start.accountID)
		}
	}
	pool.RestoreCooldowns([]balancer.Cooldown{{Account: "new", Model: old, Until: time.Now().Add(time.Minute), Reason: "rate_limited"}})
	for _, id := range []string{old, current} {
		if _, err := startGeneration(t.Context(), pool, "", sessionCreate, id); !errors.Is(err, balancer.ErrNoRequestSlot) {
			t.Fatalf("%s 未沿用旧 ID 冷却: %v", id, err)
		}
	}
}
