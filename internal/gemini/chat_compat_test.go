package gemini

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func compatCatalog(mode chatCompat, id string) (ModelCatalog, Model) {
	m := Model{ID: id, DisplayName: "4 Neon", Hash: "neon", Mode: 3}
	if id == "gemini-neon" {
		m.DisplayName = "Neon"
	}
	if mode == compatCarbon {
		m = Model{ID: "gemini-4-carbon", DisplayName: "4 Carbon", Hash: "carbon", Mode: 8}
		if id == "gemini-carbon" {
			m.ID, m.DisplayName = id, "Carbon"
		}
	}
	m.ServedNames = []string{m.DisplayName}
	m.ThinkingLevels = []ThinkingLevel{ThinkingLow, ThinkingMedium, ThinkingHigh}
	catalog := ModelCatalog{lookup: make(map[string]int), personalIntelligence: true}
	catalog.add(m)
	task := m
	task.ID += "-task"
	task.Feature = FeatureTask
	catalog.add(task)
	return catalog, m
}

func setCompatForTest(t *testing.T, neon, carbon bool) {
	t.Helper()
	oldNeon, oldCarbon := neonCompat.Load(), carbonCompat.Load()
	t.Cleanup(func() {
		SetNeonCompat(oldNeon)
		SetCarbonCompat(oldCarbon)
	})
	SetNeonCompat(neon)
	SetCarbonCompat(carbon)
}

func TestChatCompatScope(t *testing.T) {
	for _, mode := range []chatCompat{compatNeon, compatCarbon} {
		catalog, m := compatCatalog(mode, "gemini-4-neon")
		t.Run(m.ID, func(t *testing.T) {
			setCompatForTest(t, true, true)
			c := &Client{}
			if got := c.chatCompatibility(catalog, m, GenerateRequest{}); got != mode {
				t.Fatalf("both enabled: got %v, want %v", got, mode)
			}
			for name, req := range map[string]GenerateRequest{
				"unknown level": {ThinkingLevel: ThinkingLevel(99)},
				"tools":         {ClientTools: true}, "image": {Feature: FeatureImage}, "task": {Feature: FeatureTask},
				"gem": {Gem: "gem-id"}, "branch": {Branch: true}, "format": {FormatOption: 64},
				"continuation": {Conversation: NewConversationStateFrom(ConversationSnapshot{CID: "existing"})},
			} {
				if c.chatCompatibility(catalog, m, req) != compatOff {
					t.Errorf("unexpected compatibility mode for %s", name)
				}
			}
			if (&Client{guest: true}).chatCompatibility(catalog, m, GenerateRequest{}) != compatOff {
				t.Error("guest")
			}
			if c.chatCompatibility(catalog, Model{ID: "gemini-4-hydrogen", Mode: 1}, GenerateRequest{}) != compatOff {
				t.Error("other model")
			}
			if c.chatCompatibility(ModelCatalog{}, m, GenerateRequest{}) != compatOff {
				t.Error("missing task access")
			}
			for _, level := range []ThinkingLevel{ThinkingMedium, ThinkingHigh} {
				req := GenerateRequest{ThinkingLevel: level}
				want := compatOff
				if mode == compatNeon {
					want = compatNeon
				}
				if got := c.chatCompatibility(catalog, m, req); got != want {
					t.Errorf("level %s: got %v, want %v", level, got, want)
				}
				for _, unavailable := range [][]ThinkingLevel{nil, {ThinkingLow}} {
					limited := m
					limited.ThinkingLevels = unavailable
					if c.chatCompatibility(catalog, limited, req) != compatOff {
						t.Errorf("missing chat level %s", level)
					}
				}
			}
			catalog.models[1].ThinkingLevels = []ThinkingLevel{ThinkingHigh}
			if c.chatCompatibility(catalog, m, GenerateRequest{}) != compatOff {
				t.Error("no low task level")
			}
			catalog.models[1].ThinkingLevels = []ThinkingLevel{ThinkingLow}
			catalog.models[1].Hash = "different"
			if c.chatCompatibility(catalog, m, GenerateRequest{}) != compatOff {
				t.Error("mismatched task")
			}
		})
	}
}

func TestNeonCompatStream(t *testing.T) {
	for _, id := range []string{"gemini-4-neon", "gemini-neon"} {
		t.Run(id, func(t *testing.T) {
			testChatCompatStream(t, compatNeon, id)
		})
	}
}

func TestCarbonCompatStream(t *testing.T) {
	for _, id := range []string{"gemini-4-carbon", "gemini-carbon"} {
		t.Run(id, func(t *testing.T) {
			testChatCompatStream(t, compatCarbon, id)
		})
	}
}

// testChatCompatStream 经真实的载荷构造、WebChannel 解码和模型守卫校验两种模式。
func testChatCompatStream(t *testing.T, mode chatCompat, id string) {
	t.Helper()
	for _, tc := range []struct {
		name       string
		enabled    bool
		level      ThinkingLevel
		wantCompat bool
		wantErr    error
	}{
		{"disabled", false, 0, false, nil},
		{"default", true, 0, true, nil},
		{"low", true, ThinkingLow, true, nil},
		{"high", true, ThinkingHigh, mode == compatNeon, nil},
		{"medium", true, ThinkingMedium, mode == compatNeon, nil},
		{"medium disabled", false, ThinkingMedium, false, nil},
		{"high disabled", false, ThinkingHigh, false, nil},
		{"task low only medium", true, ThinkingMedium, mode == compatNeon, nil},
		{"task low only high", true, ThinkingHigh, mode == compatNeon, nil},
		{"medium downgrade", true, ThinkingMedium, mode == compatNeon, ErrModelMismatch},
		{"high downgrade", true, ThinkingHigh, mode == compatNeon, ErrModelMismatch},
		{"only low", true, ThinkingHigh, false, nil},
		{"failure", true, ThinkingLow, true, ErrUpstreamFailureText},
		{"downgrade", true, ThinkingLow, true, ErrModelMismatch},
		{"wrong hash", true, ThinkingLow, true, ErrModelMismatch},
		{"same hash downgrade", true, ThinkingLow, true, ErrModelMismatch},
		{"native downgrade", false, ThinkingHigh, false, ErrModelMismatch},
		{"missing identity", true, ThinkingLow, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 关闭待测开关时开启另一个，确认两个设置互不影响。
			if mode == compatCarbon {
				setCompatForTest(t, !tc.enabled, tc.enabled)
			} else {
				setCompatForTest(t, tc.enabled, !tc.enabled)
			}
			c, err := NewClient(AccountSource{ID: "test", DisableTelemetry: true}, "", false)
			if err != nil {
				t.Fatal(err)
			}
			catalog, m := compatCatalog(mode, id)
			if tc.name == "only low" {
				m.ThinkingLevels = []ThinkingLevel{ThinkingLow}
				catalog.models[0] = m
			}
			if strings.HasPrefix(tc.name, "task low only") {
				catalog.models[1].ThinkingLevels = []ThinkingLevel{ThinkingLow}
			}
			c.bootstrap = &Bootstrap{Catalog: catalog, Language: "en", AccountTier: AccountTier{Tier: "pro", TierCode: 2}}
			stub := &telemetryStubClient{HttpClient: c.httpClient, sendDone: make(chan struct{}), editReply: func(root []any) {
				root[39], root[42] = m.Hash, m.DisplayName
				if tc.wantErr == ErrModelMismatch {
					root[39], root[42] = "hydrogen", "4 Hydrogen"
				}
				if tc.name == "same hash downgrade" || tc.name == "native downgrade" {
					root[39], root[42] = m.Hash, "3.5 Flash-Lite"
				}
				if tc.name == "wrong hash" {
					root[42] = m.DisplayName
				}
				if tc.name == "missing identity" {
					root[39], root[42] = nil, nil
				}
				if tc.wantErr == ErrUpstreamFailureText {
					root[31] = 1
					root[4].([]any)[0].([]any)[1] = []any{upstreamFailureTexts[0]}
				}
			}}
			c.httpClient = stub
			var got ConversationSnapshot
			var text string
			err = c.Stream(t.Context(), GenerateRequest{Model: m.ID, Prompt: "test", ThinkingLevel: tc.level, OnSession: func(s ConversationSnapshot) { got = s }}, func(e Event) error {
				if e.Kind == EventText {
					text = e.Snapshot
				}
				return nil
			})
			if tc.name == "missing identity" {
				var pe *ProtocolError
				if !errors.As(err, &pe) || pe.HTTPStatus != 502 {
					t.Fatalf("missing identity: %v", err)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if got.CID != "c_cid1" || !got.Saved || got.ThinkingLevel != m.thinkingLevel(tc.level) {
				t.Fatalf("unexpected cleanup snapshot: %+v", got)
			}
			if (err == nil && text != "OK") || (err != nil && text != "") {
				t.Fatalf("text=%q", text)
			}
			stub.mu.Lock()
			defer stub.mu.Unlock()
			var inner []any
			for _, r := range stub.requests {
				if strings.Contains(r.URL, "rpcids=L5adhe") || strings.Contains(r.URL, "rpcids=UVb0T") {
					t.Fatal("unexpected Task onboarding")
				}
				q, _ := url.ParseQuery(string(r.Body))
				if q.Get("count") != "2" {
					continue
				}
				var msg []any
				if err := json.Unmarshal([]byte(q.Get("req0___data__")), &msg); err != nil {
					t.Fatal(err)
				}
				inner, _ = arrayAt(msg, 0, 7, 4, 0)
			}
			if len(inner) != 99 {
				t.Fatalf("payload length %d", len(inner))
			}
			wantFeature, personal := float64(0), float64(1)
			if tc.wantCompat {
				wantFeature, personal = float64(FeatureTask), 0
			}
			if inner[49] != wantFeature || inner[45] != nil || inner[67] != personal || inner[79] != float64(m.Mode) || inner[80] != float64(m.thinkingLevel(tc.level)) {
				t.Fatalf("feature=%v temporary=%v personal=%v mode=%v thinking=%v", inner[49], inner[45], inner[67], inner[79], inner[80])
			}
			// 逐槽检查从 WebChannel 实际发出的配置，兼容模式关闭时也核对原始参数。
			want := map[int]any{6: []int{0}, 30: []int{4, 27, 28, 16, 19, 12}, 68: 1, 83: nil, 91: 0, 96: 0, 98: 1}
			if mode == compatCarbon && tc.wantCompat {
				want = map[int]any{6: []int{1}, 30: []int{}, 68: 2, 83: 1, 91: 1, 96: 1, 98: 1}
			}
			for slot, value := range want {
				got, _ := json.Marshal(inner[slot])
				expected, _ := json.Marshal(value)
				if string(got) != string(expected) {
					t.Errorf("inner[%d]=%s, want %s", slot, got, expected)
				}
			}
		})
	}
}

// 测试实际目录观察和多次改名，避免只测试预设别名。
func TestChatCompatCatalogRenames(t *testing.T) {
	setCompatForTest(t, true, true)
	isolateModelNameState(t)
	for _, tc := range []struct {
		mode chatCompat
		name string
		num  int
	}{{compatNeon, "neon", 3}, {compatCarbon, "carbon", 8}} {
		legacy, current := "gemini-4-"+tc.name, "gemini-"+tc.name
		for _, id := range []string{legacy, current, "new-" + tc.name, "next-" + tc.name} {
			m := Model{ID: id, Mode: tc.num, Position: "chat/" + tc.name, Hash: tc.name, ThinkingLevels: []ThinkingLevel{ThinkingLow, ThinkingMedium, ThinkingHigh}}
			cat := ModelCatalog{lookup: make(map[string]int)}
			cat.add(m)
			task := m
			task.ID += "-task"
			task.Position = "task/" + tc.name
			task.Feature = FeatureTask
			cat.add(task)
			check := func(want chatCompat) {
				t.Helper()
				got := (&Client{accountID: tc.name}).chatCompatibility(cat, m, GenerateRequest{ThinkingLevel: ThinkingLow})
				if got != want {
					t.Fatalf("%s: got mode %v, want %v", id, got, want)
				}
			}
			if id != legacy && id != current {
				check(compatOff)
			}
			observeCatalog(tc.name, "pro", cat)
			check(tc.mode)
			if id == legacy {
				continue
			}
			resolved, err := cat.Resolve(legacy)
			if err != nil || resolved.ID != id {
				t.Fatalf("resolve %s: %s, %v", legacy, resolved.ID, err)
			}
			for _, key := range []string{legacy, current, id} {
				keys := ModelPolicyKeys(key)
				if keys[0] != id || !slices.Contains(keys, legacy) || !slices.Contains(keys, current) {
					t.Fatalf("%s: %v", key, keys)
				}
			}
			if id != current {
				// 另一个账号用不同 hash 观察到同一次改名，并刷新全局记录。
				other := ModelCatalog{models: []Model{{ID: current, Hash: "other", Position: m.Position}}}
				observeCatalog("other-"+tc.name, "pro", other)
				other.models[0].ID = id
				observeCatalog("other-"+tc.name, "pro", other)
				observeCatalog(tc.name, "pro", cat)
				check(tc.mode)
				fresh := &Client{accountID: "fresh-" + tc.name}
				observeCatalog(fresh.accountID, "pro", cat)
				if got := fresh.chatCompatibility(cat, m, GenerateRequest{ThinkingLevel: ThinkingLow}); got != tc.mode {
					t.Fatalf("改名后导入的账号 %s 未匹配同层级的目录证据: %v", id, got)
				}
				m.Hash = "unrelated"
				cat.models[1].Hash = m.Hash
				check(compatOff)
			}
		}
	}
}
