package adapter

import (
	"testing"
	"time"
)

func TestHedgeMatchesKnownModelRename(t *testing.T) {
	previous := hedgeSettings.Load()
	t.Cleanup(func() { hedgeSettings.Store(previous) })
	SetFirstEventHedge(FirstEventHedge{After: 7 * time.Second, Models: []string{"gemini-4-carbon"}})

	for _, model := range []string{"gemini-carbon", "gemini-4-carbon"} {
		if delay, ok := hedgeDelay(model); !ok || delay != 7*time.Second {
			t.Errorf("hedgeDelay(%q) = %v, %v, want 7s, true", model, delay, ok)
		}
	}
	if _, ok := hedgeDelay("gemini-neon"); ok {
		t.Error("Neon unexpectedly matched Carbon hedge policy")
	}
}

func TestFirstEventStatsShareKnownModelRename(t *testing.T) {
	firstEvents.mu.Lock()
	previous := firstEvents.samples
	firstEvents.samples = make(map[string][]firstEventSample)
	firstEvents.mu.Unlock()
	t.Cleanup(func() {
		firstEvents.mu.Lock()
		firstEvents.samples = previous
		firstEvents.mu.Unlock()
	})

	now := time.Now()
	firstEvents.observe("gemini-4-carbon", now, 3*time.Second)
	got, samples := firstEvents.p95("gemini-carbon", now)
	if got != 3*time.Second || samples != 1 {
		t.Fatalf("p95 for renamed model = %v, %d, want 3s, 1", got, samples)
	}
}
