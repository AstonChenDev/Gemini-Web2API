package adapter

import (
	"context"
	"encoding/json"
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
