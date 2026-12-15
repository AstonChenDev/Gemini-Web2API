package gemini

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func neonCatalog() (ModelCatalog, Model) {
	m := Model{ID: "gemini-4-neon", Hash: "neon", Mode: 3, ThinkingLevels: []ThinkingLevel{ThinkingLow, ThinkingMedium, ThinkingHigh}}
	catalog := ModelCatalog{lookup: make(map[string]int), personalIntelligence: true}
	catalog.add(m)
	task := m
	task.ID += "-task"
	task.Feature = FeatureTask
	task.ThinkingLevels = []ThinkingLevel{ThinkingLow}
	catalog.add(task)
	return catalog, m
}

func TestNeonCompatScope(t *testing.T) {
	previous := neonCompat.Load()
	t.Cleanup(func() { SetNeonCompat(previous) })
	SetNeonCompat(true)
	c := &Client{}
	catalog, m := neonCatalog()
	for name, req := range map[string]GenerateRequest{
		"medium": {ThinkingLevel: ThinkingMedium}, "high": {ThinkingLevel: ThinkingHigh},
		"tools": {ClientTools: true}, "image": {Feature: FeatureImage}, "task": {Feature: FeatureTask},
		"gem": {Gem: "gem-id"}, "branch": {Branch: true}, "format": {FormatOption: 64},
		"continuation": {Conversation: NewConversationStateFrom(ConversationSnapshot{CID: "existing"})},
	} {
		if c.useNeonCompat(catalog, m, req) {
			t.Errorf("unexpected compatibility mode for %s", name)
		}
	}
	if (&Client{guest: true}).useNeonCompat(catalog, m, GenerateRequest{}) {
		t.Error("guest")
	}
	if c.useNeonCompat(catalog, Model{ID: "gemini-4-hydrogen", Mode: 1}, GenerateRequest{}) {
		t.Error("other model")
	}
	if c.useNeonCompat(ModelCatalog{}, m, GenerateRequest{}) {
		t.Error("missing task access")
	}
	catalog.models[1].ThinkingLevels = []ThinkingLevel{ThinkingHigh}
	if c.useNeonCompat(catalog, m, GenerateRequest{}) {
		t.Error("no low task level")
	}
	catalog.models[1].ThinkingLevels = []ThinkingLevel{ThinkingLow}
	catalog.models[1].Hash = "different"
	if c.useNeonCompat(catalog, m, GenerateRequest{}) {
		t.Error("mismatched task")
	}
}

func TestNeonCompatStream(t *testing.T) {
	previous := neonCompat.Load()
	t.Cleanup(func() { SetNeonCompat(previous) })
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
		{"high", true, ThinkingHigh, false, nil},
		{"medium", true, ThinkingMedium, false, nil},
		{"only low", true, ThinkingHigh, false, nil},
		{"failure", true, ThinkingLow, true, ErrUpstreamFailureText},
		{"downgrade", true, ThinkingLow, true, ErrModelMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetNeonCompat(tc.enabled)
			c, err := NewClient(AccountSource{ID: "test", DisableTelemetry: true}, "", false)
			if err != nil {
				t.Fatal(err)
			}
			catalog, m := neonCatalog()
			if tc.name == "only low" {
				m.ThinkingLevels = []ThinkingLevel{ThinkingLow}
				catalog.models[0] = m
			}
			c.bootstrap = &Bootstrap{Catalog: catalog, Language: "en", AccountTier: AccountTier{Tier: "pro", TierCode: 2}}
			stub := &telemetryStubClient{HttpClient: c.httpClient, sendDone: make(chan struct{}), editReply: func(root []any) {
				if tc.wantErr != ErrModelMismatch {
					root[39], root[42] = m.Hash, "4 Neon"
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
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if got.CID != "c_cid1" || got.Saved != tc.wantCompat {
				t.Fatalf("unexpected cleanup snapshot: %+v", got)
			}
			if (tc.wantErr == nil && text != "OK") || (tc.wantErr != nil && text != "") {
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
			wantFeature, temporary := float64(0), any(float64(1))
			if tc.wantCompat {
				wantFeature, temporary = float64(FeatureTask), nil
			}
			if inner[49] != wantFeature || inner[83] != nil || inner[45] != temporary || inner[67] != float64(0) || inner[79] != float64(3) || inner[80] != float64(m.thinkingLevel(tc.level)) {
				t.Fatalf("feature=%v task=%v temporary=%v personal=%v mode=%v thinking=%v", inner[49], inner[83], inner[45], inner[67], inner[79], inner[80])
			}
		})
	}
}
