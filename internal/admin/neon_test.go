package admin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
)

func TestNeonCompatSettings(t *testing.T) {
	const key = "GEMINI_NEON_COMPAT"
	t.Setenv(key, "")
	cfg := config.Load()
	if cfg.NeonCompat {
		t.Fatal("must be opt-in")
	}
	path := filepath.Join(t.TempDir(), ".env")
	var applied bool
	settings := NewSettings(path, cfg, func(next config.Config) { applied = next.NeonCompat })
	for _, enabled := range []bool{true, false} {
		if err := settings.Update(ConfigUpdate{NeonCompat: &enabled}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if applied != enabled || settings.View().NeonCompat != enabled || strings.Contains(string(data), key+"=true") != enabled {
			t.Fatalf("new value was not applied and persisted: %v", enabled)
		}
	}
	t.Setenv(key, "true")
	if !config.Load().NeonCompat {
		t.Fatal("environment not respected")
	}
	if _, err := config.Validate(key, "invalid"); err == nil {
		t.Fatal("invalid value accepted")
	}
}
