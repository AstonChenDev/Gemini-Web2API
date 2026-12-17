package config

import (
	"slices"
	"testing"

	"github.com/joho/godotenv"
)

func TestLoadGenerationLimits(t *testing.T) {
	t.Setenv("MODEL_GENERATION_LIMITS", "")
	defaults := Load().ModelGenerationLimits
	neon, ok := defaults["gemini-4-neon"]
	if !ok || len(defaults) != 1 || neon.FirstEventTimeout == nil || *neon.FirstEventTimeout != 60 ||
		neon.FirstTextTimeout != 180 || neon.StreamIdleTimeout != 120 ||
		neon.MaxAccountSwitches == nil || *neon.MaxAccountSwitches != 0 ||
		neon.MaxRegenerations == nil || *neon.MaxRegenerations != 0 {
		t.Fatalf("默认策略错误：%+v", defaults)
	}
	parsed, err := godotenv.Read("../../.env.example")
	if err != nil || parsed["MODEL_GENERATION_LIMITS"] != defaultModelGenerationLimits {
		t.Fatalf("示例配置与默认策略不一致：%v", err)
	}
	t.Setenv("MODEL_GENERATION_LIMITS", `{"other":{"max_regenerations":1,"first_text_timeout":30}}`)
	custom := Load().ModelGenerationLimits
	other := custom["other"]
	if len(custom) != 1 || other.FirstTextTimeout != 30 || other.MaxRegenerations == nil || *other.MaxRegenerations != 1 ||
		other.MaxAccountSwitches != nil || other.FirstEventTimeout != nil {
		t.Fatalf("未填写的字段应继承全局设置：%+v", custom)
	}
	t.Setenv("MODEL_GENERATION_LIMITS", "{}")
	if len(Load().ModelGenerationLimits) != 0 {
		t.Fatal("空对象应恢复全部模型的原有策略")
	}
}

func TestInvalidGenerationLimits(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{} {}`, `{"a":null}`, `{"":{}}`, `{"models/a":{}}`,
		`{"a":{"first_text_timout":1}}`, `{"a":{"first_event_timeout":-1}}`,
		`{"a":{"stream_idle_timeout":9223372037}}`, `{"a":{"max_account_switches":-1}}`,
		`{"a":{"max_regenerations":1.2}}`, `{"a":{},"b":{"first_text_timeout":-1}}`,
	} {
		t.Setenv("MODEL_GENERATION_LIMITS", raw)
		cfg := Load()
		if !slices.ContainsFunc(cfg.Invalid, func(v InvalidValue) bool { return v.Key == "MODEL_GENERATION_LIMITS" }) ||
			len(cfg.ModelGenerationLimits) != 1 || cfg.ModelGenerationLimits["gemini-4-neon"].FirstTextTimeout != 180 {
			t.Errorf("配置 %s 应提示错误并整体回退", raw)
		}
	}
}
