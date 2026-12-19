package balancer

import (
	"testing"
	"time"
)

func TestModelBindingMatchesKnownRename(t *testing.T) {
	p := NewAccountPool(time.Minute, time.Minute)
	p.SetModelAccounts(map[string][]string{"gemini-4-carbon": {"account-1"}})
	p.mu.Lock()
	accounts, ok := p.modelBinding("gemini-carbon")
	p.mu.Unlock()
	if !ok || len(accounts) != 1 || accounts[0] != "account-1" {
		t.Fatalf("modelBinding(gemini-carbon) = %v, %v", accounts, ok)
	}
}
