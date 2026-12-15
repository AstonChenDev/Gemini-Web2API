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

// TestCarbonCompatSettings 分别切换两种兼容模式，检查写回、热更新和环境变量锁定。
func TestCarbonCompatSettings(t *testing.T) {
	const key = "GEMINI_CARBON_COMPAT"
	t.Setenv(key, "")
	t.Setenv("GEMINI_NEON_COMPAT", "true")
	cfg := config.Load()
	if cfg.CarbonCompat || !cfg.NeonCompat {
		t.Fatal("Carbon must be opt-in independently of Neon")
	}
	path := filepath.Join(t.TempDir(), ".env")
	var applied config.Config
	settings := NewSettings(path, cfg, func(next config.Config) { applied = next })
	for _, enabled := range []bool{true, false} {
		if err := settings.Update(ConfigUpdate{CarbonCompat: &enabled}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		view := settings.View()
		if !applied.NeonCompat || !view.NeonCompat || applied.CarbonCompat != enabled || view.CarbonCompat != enabled ||
			strings.Contains(string(data), key+"=true") != enabled || view.RestartRequired {
			t.Fatalf("unexpected compatibility settings after carbon_compat=%v", enabled)
		}
	}
	t.Setenv(key, "true")
	cfg = config.Load()
	if !cfg.CarbonCompat {
		t.Fatal("environment not respected")
	}
	cfg.Locked = map[string]string{key: "env"}
	locked := NewSettings(path, cfg, func(config.Config) { t.Fatal("locked setting applied") })
	off := false
	if err := locked.Update(ConfigUpdate{CarbonCompat: &off}); err == nil {
		t.Fatal("changed a locked setting")
	}
	t.Setenv(key, "invalid")
	if config.Load().CarbonCompat {
		t.Fatal("invalid config enabled compatibility")
	}
	if _, err := config.Validate(key, "invalid"); err == nil {
		t.Fatal("invalid value accepted")
	}
}
