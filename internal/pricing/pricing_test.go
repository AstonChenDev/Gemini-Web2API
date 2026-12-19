package pricing

import (
	"testing"
	"time"
)

func TestLookupKnownModelRenames(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		alias string
		price Price
	}{
		{"Neon current", "gemini-neon", Price{Input: 3, Output: 15}},
		{"Neon legacy", "gemini-4-neon", Price{Input: 3, Output: 15}},
		{"Neon task legacy", "gemini-4-neon-task", Price{Input: 3, Output: 15}},
		{"Carbon current", "gemini-carbon", Price{Input: 2, Output: 10}},
		{"Carbon legacy", "gemini-4-carbon", Price{Input: 2, Output: 10}},
		{"Carbon task current", "gemini-carbon-task", Price{Input: 2, Output: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Lookup(tc.alias, at)
			if !ok || got.Input != tc.price.Input || got.Output != tc.price.Output {
				t.Fatalf("Lookup(%q) = %+v, %v, want %+v, true", tc.alias, got, ok, tc.price)
			}
		})
	}
}
