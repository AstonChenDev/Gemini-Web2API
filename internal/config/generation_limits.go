package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const defaultModelGenerationLimits = `{"gemini-4-neon":{"first_event_timeout":60,"first_text_timeout":180,"stream_idle_timeout":120,"max_account_switches":0,"max_regenerations":0}}`

// GenerationLimits 是单个模型的生成策略。超时单位为秒，0 关闭该项。
// 带全局默认值的字段用指针区分“沿用默认值”和“明确设为零”。
type GenerationLimits struct {
	FirstEventTimeout  *int `json:"first_event_timeout,omitempty"`
	FirstTextTimeout   int  `json:"first_text_timeout"`
	StreamIdleTimeout  int  `json:"stream_idle_timeout"`
	MaxAccountSwitches *int `json:"max_account_switches,omitempty"`
	MaxRegenerations   *int `json:"max_regenerations,omitempty"`
}

// ParseGenerationLimits 在启动和管理端保存时整体验证模型策略，避免拼错键名或秒数溢出后悄悄放宽限制。
func ParseGenerationLimits(raw string) (map[string]GenerationLimits, error) {
	var limits map[string]*GenerationLimits
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&limits); err != nil {
		return nil, err
	}
	if limits == nil || strings.TrimSpace(raw[decoder.InputOffset():]) != "" {
		return nil, errors.New("必须是以模型 ID 为键的 JSON 对象")
	}
	result := make(map[string]GenerationLimits, len(limits))
	for id, limit := range limits {
		if id == "" || id != strings.ToLower(id) || strings.ContainsAny(id, "/ \t\r\n") || limit == nil {
			return nil, fmt.Errorf("请使用不带前缀的小写模型 ID 并提供策略对象：%q", id)
		}
		for _, seconds := range []*int{limit.FirstEventTimeout, &limit.FirstTextTimeout, &limit.StreamIdleTimeout} {
			if seconds != nil && (*seconds < 0 || int64(*seconds) > math.MaxInt64/int64(time.Second)) {
				return nil, fmt.Errorf("%s 的超时必须是有效的非负整数秒", id)
			}
		}
		for _, count := range []*int{limit.MaxAccountSwitches, limit.MaxRegenerations} {
			if count != nil && *count < 0 {
				return nil, fmt.Errorf("%s 的次数必须是有效的非负整数", id)
			}
		}
		result[id] = *limit
	}
	return result, nil
}
