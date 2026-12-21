package adapter

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
)

func installTestLimits(t *testing.T) generationLimits {
	t.Helper()
	prev, _ := modelGenerationLimits.Load().(map[string]config.GenerationLimits)
	mapping := config.ModelAliases()
	t.Cleanup(func() {
		SetModelGenerationLimits(prev)
		config.SetModelMapping(mapping)
	})
	t.Setenv("MODEL_GENERATION_LIMITS", "")
	t.Setenv("MODEL_MAPPING", "")
	SetModelGenerationLimits(config.Load().ModelGenerationLimits)
	return limitsForModel("gemini-4-neon")
}

func TestLimitsForModel(t *testing.T) {
	previousEvent, previousSwitches := firstEventTimeout.Load(), accountSwitches.Load()
	t.Cleanup(func() {
		firstEventTimeout.Store(previousEvent)
		accountSwitches.Store(previousSwitches)
	})
	SetAccountSwitches(3)
	SetFirstEventTimeout(9 * time.Second)
	neon := installTestLimits(t)
	config.SetModelMapping(map[string]string{"alias": "gemini-4-neon"})
	if neon != (generationLimits{firstEvent: time.Minute, firstText: 3 * time.Minute, idle: 2 * time.Minute}) ||
		limitsForModel(config.MapModel("models/alias")) != neon {
		t.Fatalf("Neon 策略不正确：%+v", neon)
	}
	global := generationLimits{firstEvent: 9 * time.Second, switches: 3, regenerations: 3}
	for _, model := range []string{"gemini-4-hydrogen", "gemini-4-neon-other", "gemini-4-carbon"} {
		if got := limitsForModel(model); got != global {
			t.Errorf("%s 受到了其他模型影响：%+v", model, got)
		}
	}
	SetModelGenerationLimits(nil)
	if limitsForModel("gemini-4-neon") != global {
		t.Fatal("移除模型配置后仍有覆盖")
	}
}

// TestGenerationLimitSnapshot 验证领取账号后保存新值不会改变已受理的请求，
// 即使稍后才开始流式读取或重试。空模型用于跳过测试账号的在线目录加载。
func TestGenerationLimitSnapshot(t *testing.T) {
	installTestLimits(t)
	synctest.Test(t, func(t *testing.T) {
		pool := testGenerationPool(t)
		reserve := func(seconds int) *generationStart {
			zero := 0
			SetModelGenerationLimits(map[string]config.GenerationLimits{
				"": {FirstEventTimeout: &seconds, MaxAccountSwitches: &zero, MaxRegenerations: &zero},
			})
			start, err := startGeneration(t.Context(), pool, "", sessionCreate, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(start.close)
			return start
		}
		old, fresh := reserve(4), reserve(1)
		for _, tc := range []struct {
			start   *generationStart
			timeout time.Duration
		}{{fresh, time.Second}, {old, 4 * time.Second}} {
			began := time.Now()
			_, _, err := generateWithAccounts(t.Context(), pool, tc.start, ToolBridge{}, nil, nil,
				func(string, bool, ToolBridge, *atomic.Bool) attemptRunner {
					return func(ctx context.Context, _ *gemini.Client, _ string, _ func(gemini.Event) error) (generationResult, error) {
						<-ctx.Done()
						return generationResult{}, ctx.Err()
					}
				})
			if upstreamStatus(err) != 504 || time.Since(began) != tc.timeout {
				t.Fatalf("等待 %v，预期 %v，错误 %v", time.Since(began), tc.timeout, err)
			}
		}
	})
}

func testGenerationPool(t *testing.T) *balancer.AccountPool {
	t.Helper()
	pool := balancer.NewAccountPool(time.Minute, time.Minute)
	for _, id := range []string{"a", "b"} {
		client, err := gemini.NewClient(gemini.AccountSource{ID: id, DisableTelemetry: true}, "", false)
		if err != nil {
			t.Fatal(err)
		}
		pool.Add(client, id)
		t.Cleanup(func() {
			if client.Pending() != 0 {
				t.Errorf("账号 %s 的请求槽未归还", id)
			}
			client.CloseIdleConnections()
		})
	}
	return pool
}

// 使用虚拟时间和真实调度流程，验证迟到的分片不会重启生成或写给下游。
func TestGenerationTimeouts(t *testing.T) {
	limits := installTestLimits(t)
	type step struct {
		at    int
		event gemini.Event
	}
	thought := gemini.Event{Kind: gemini.EventThought, Delta: "thinking"}
	text := gemini.Event{Kind: gemini.EventText, Delta: "正文"}
	meta := gemini.Event{Kind: gemini.EventMetadata}
	for _, tc := range []struct {
		name    string
		steps   []step
		seconds int
		reason  string
	}{
		{"no content", []step{{30, meta}, {50, gemini.Event{Kind: gemini.EventText, Candidate: 1, Delta: "other"}}}, 60, "FIRST_EVENT_TIMEOUT"},
		{"thinking then idle", []step{{10, thought}, {119, meta}}, 130, "STREAM_IDLE_TIMEOUT"},
		{"thinking does not extend first text", []step{{20, thought}, {90, thought}, {170, thought}}, 180, "FIRST_TEXT_TIMEOUT"},
		{"whitespace", []step{{30, thought}, {130, gemini.Event{Kind: gemini.EventText, Delta: " \n"}}}, 180, "FIRST_TEXT_TIMEOUT"},
		{"output then idle", []step{{30, thought}, {100, text}, {185, text}, {250, meta}}, 305, "STREAM_IDLE_TIMEOUT"},
		{"replacement snapshot", []step{{20, thought}, {100, gemini.Event{Kind: gemini.EventText, Operation: gemini.SnapshotReplace, Snapshot: "正文"}}}, 220, "STREAM_IDLE_TIMEOUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pool := testGenerationPool(t)
				started := time.Now()
				trace, ctx := logging.NewRequest(t.Context(), "POST", "/test", "")
				defer trace.Finish(504, false)
				var emitted, tries int
				runner := func(string, bool, ToolBridge, *atomic.Bool) attemptRunner {
					return func(ctx context.Context, _ *gemini.Client, _ string, emit func(gemini.Event) error) (generationResult, error) {
						tries++
						for _, item := range tc.steps {
							time.Sleep(time.Duration(item.at)*time.Second - time.Since(started))
							if err := emit(item.event); err != nil {
								return generationResult{}, err
							}
						}
						<-ctx.Done()
						_ = emit(text)
						return generationResult{}, ctx.Err()
					}
				}
				_, _, err := generateWithAccounts(ctx, pool, &generationStart{newSession: true, limits: limits}, ToolBridge{}, func(gemini.Event) error {
					emitted++
					return nil
				}, nil, runner)
				if err == nil || upstreamStatus(err) != http.StatusGatewayTimeout || !strings.Contains(err.Error(), tc.reason) ||
					time.Since(started) != time.Duration(tc.seconds)*time.Second || tries != 1 || emitted != len(tc.steps) {
					t.Fatalf("err=%v elapsed=%v tries=%d emitted=%d", err, time.Since(started), tries, emitted)
				}
				if attempts := trace.Snapshot().Attempts; len(attempts) != 1 || attempts[0].Status != 504 {
					t.Fatalf("超时记录错误：%+v", attempts)
				}
			})
		})
	}
}

func TestGenerationRetryLimits(t *testing.T) {
	neon := installTestLimits(t)
	previousQuota := quotaSwitches.Load()
	SetQuotaSwitches(1)
	t.Cleanup(func() { quotaSwitches.Store(previousQuota) })
	transient := &gemini.ProtocolError{HTTPStatus: 502, Code: 502, Retryable: true}
	quota := &gemini.ProtocolError{HTTPStatus: 429, Code: 429, Retryable: true}
	for _, tc := range []struct {
		name    string
		limits  generationLimits
		failure error
		rebuild bool
		want    int
	}{
		{"Neon 502", neon, transient, false, 1},
		{"Neon fixed failure", neon, &outputMismatchError{err: transient}, false, 1},
		{"Neon rebuild", neon, transient, true, 1},
		{"Neon lost session", neon, gemini.ErrConversationLost, true, 1},
		{"Neon quota", neon, quota, false, 2},
		{"other same account", generationLimits{regenerations: 3}, transient, false, 4},
		{"other switch", generationLimits{switches: 1}, transient, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testGenerationPool(t)
			start := &generationStart{newSession: !tc.rebuild, rebuildable: tc.rebuild, limits: tc.limits}
			if tc.rebuild {
				start.sessionKey = "prior"
			}
			var ids []string
			_, _, err := generateWithAccounts(t.Context(), pool, start, ToolBridge{}, nil, nil,
				func(string, bool, ToolBridge, *atomic.Bool) attemptRunner {
					return func(_ context.Context, _ *gemini.Client, id string, _ func(gemini.Event) error) (generationResult, error) {
						ids = append(ids, id)
						return generationResult{}, tc.failure
					}
				})
			if !errors.Is(err, tc.failure) || len(ids) != tc.want || (tc.want == 2 && ids[0] == ids[1]) {
				t.Errorf("err=%v accounts=%v want=%d", err, ids, tc.want)
			}
		})
	}
}

// 正文开始后只保留无进展检查，正常的长回答可以超过三分钟。
func TestGenerationCompletionAndCancellation(t *testing.T) {
	neon := installTestLimits(t)
	for _, name := range []string{"long stream", "background", "client cancelled", "hydrogen"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				pool := testGenerationPool(t)
				limits := neon
				switch name {
				case "background":
					ctx = withBackgroundJob(ctx)
				case "hydrogen":
					limits = limitsForModel("gemini-4-hydrogen")
				}
				tries := 0
				_, _, err := generateWithAccounts(ctx, pool, &generationStart{newSession: true, limits: limits}, ToolBridge{}, nil, nil,
					func(string, bool, ToolBridge, *atomic.Bool) attemptRunner {
						return func(ctx context.Context, _ *gemini.Client, _ string, emit func(gemini.Event) error) (generationResult, error) {
							tries++
							switch name {
							case "client cancelled":
								time.Sleep(time.Second)
								cancel()
								<-ctx.Done()
								return generationResult{}, ctx.Err()
							case "long stream":
								for _, wait := range []int{59, 119, 119, 119} {
									time.Sleep(time.Duration(wait) * time.Second)
									if err := emit(gemini.Event{Kind: gemini.EventText, Delta: "正文"}); err != nil {
										return generationResult{}, err
									}
								}
							default:
								time.Sleep(4 * time.Minute)
							}
							return generationResult{}, ctx.Err()
						}
					})
				if tries != 1 || (name == "client cancelled" && !errors.Is(err, context.Canceled)) || (name != "client cancelled" && err != nil) {
					t.Errorf("tries=%d err=%v", tries, err)
				}
			})
		})
	}
}

type policyRenameStore map[string]gemini.ModelRename

func (r policyRenameStore) LoadModelNames() (map[string]gemini.ModelRename, map[string]gemini.AccountCatalog, error) {
	return r, nil, nil
}

func (policyRenameStore) SaveModelNames(string, gemini.AccountCatalog, map[string]gemini.ModelRename) error {
	return nil
}

func TestLimitsAfterCatalogRename(t *testing.T) {
	prevEvent, prevSwitches := firstEventTimeout.Load(), accountSwitches.Load()
	t.Cleanup(func() { firstEventTimeout.Store(prevEvent); accountSwitches.Store(prevSwitches) })
	SetFirstEventTimeout(9 * time.Second)
	SetAccountSwitches(3)
	neon := installTestLimits(t)
	if got := limitsForModel("models/gemini-neon"); got != neon || got.firstText != 180*time.Second {
		t.Fatalf("cold start: %+v", got)
	}
	// 先装载策略，再更新目录，下一轮请求应立即使用原有配置。
	stats := firstEventStats{samples: make(map[string][]firstEventSample)}
	now := time.Now()
	stats.observe("gemini-4-neon", now, 3*time.Second)
	previous := policyRenameStore(gemini.ModelRenames())
	if err := gemini.LoadModelNames(policyRenameStore{
		"gemini-neon": {Current: "future-neon"},
		"older":       {Current: "future"},
		"old":         {Current: "future"},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := gemini.LoadModelNames(previous); err != nil {
			t.Error(err)
		}
	})
	stats.observe("future-neon", now, time.Second)
	for _, id := range []string{"gemini-4-neon", "gemini-neon", "google/future-neon[1m]"} {
		if p95, n := stats.p95(id, now); p95 != 3*time.Second || n != 2 {
			t.Fatalf("改名后 %s 的首事件 p95=%v，样本数=%d", id, p95, n)
		}
		if got := limitsForModel(id); got != neon {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	limits := map[string]config.GenerationLimits{
		"old": {FirstTextTimeout: 20}, "older": {FirstTextTimeout: 40},
		"gemini-carbon": {StreamIdleTimeout: 12},
	}
	SetModelGenerationLimits(limits)
	if got := limitsForModel("gemini-4-carbon"); got.idle != 12*time.Second {
		t.Fatal(got)
	}
	for _, id := range []string{"future", "older", "old"} {
		if got := limitsForModel(id); got.firstText != 20*time.Second || got.firstEvent != 9*time.Second || got.switches != 3 {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	limits["future"] = config.GenerationLimits{FirstTextTimeout: 55}
	SetModelGenerationLimits(limits)
	if got := limitsForModel("old"); got.firstText != 55*time.Second {
		t.Fatal(got)
	}
	if got := limitsForModel("future-task"); got.firstText != 0 {
		t.Fatal(got)
	}
}

// TestLocalMCPTimeoutAfterToolCall 验证工具进度解除首事件等待，首段正文超时后不能重复执行工具。
func TestLocalMCPTimeoutAfterToolCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := testGenerationPool(t)
		start, err := startGeneration(t.Context(), pool, "", sessionCreate, "")
		if err != nil {
			t.Fatal(err)
		}
		defer start.close()
		start.localExclusive = true
		start.limits = generationLimits{firstEvent: time.Second, firstText: 3 * time.Second, switches: 1, regenerations: 3}
		began := time.Now()
		calls := 0
		_, _, err = generateWithAccounts(t.Context(), pool, start, ToolBridge{}, nil, nil,
			func(_ string, _ bool, _ ToolBridge, called *atomic.Bool) attemptRunner {
				return func(ctx context.Context, _ *gemini.Client, _ string, emit func(gemini.Event) error) (generationResult, error) {
					calls++
					event := gemini.Event{Kind: gemini.EventMCPTool, Delta: "write_file"}
					markLocalToolEvent(event, gemini.Model{CustomAppID: "test"}, called)
					if err := emit(event); err != nil {
						return generationResult{}, err
					}
					<-ctx.Done()
					return generationResult{}, ctx.Err()
				}
			})
		var protocol *gemini.ProtocolError
		if !errors.As(err, &protocol) || protocol.HTTPStatus != 504 || protocol.Retryable || calls != 1 || time.Since(began) != 3*time.Second {
			t.Fatalf("工具已执行，期望 3 秒时返回不可重试的 504，实际 %v，调用 %d 次，等待 %v", err, calls, time.Since(began))
		}
	})
}
