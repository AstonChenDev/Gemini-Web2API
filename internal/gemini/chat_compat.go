package gemini

import (
	"slices"
	"sync/atomic"
)

// chatCompat 是本轮普通对话使用的兼容参数。保留原有模型、思考强度与 Feature，
// 让响应继续通过同一套模型校验、失败检测和会话清理逻辑。
type chatCompat uint8

const (
	compatOff chatCompat = iota
	compatNeon
	compatCarbon
)

var neonCompat, carbonCompat atomic.Bool

// SetNeonCompat 设置普通 Neon 新对话的兼容模式，不重启账号客户端。
func SetNeonCompat(enabled bool) {
	neonCompat.Store(enabled)
}

// SetCarbonCompat 独立设置普通 Carbon 新对话的兼容模式。
func SetCarbonCompat(enabled bool) {
	carbonCompat.Store(enabled)
}

// chatCompatibility 仅处理登录账号的普通新对话。Neon 可使用同档兼容参数，
// Carbon 仍限默认档和 Low。只检查当前账号的目录，不改写请求的思考强度。
func (c *Client) chatCompatibility(catalog ModelCatalog, model Model, request GenerateRequest) chatCompat {
	var mode chatCompat
	switch {
	// 账号目录会陆续从 4 Neon 改为 Neon，解析旧别名后拿到的是当前目录 ID。
	case (model.ID == "gemini-4-neon" || model.ID == "gemini-neon") && model.Mode == 3 && neonCompat.Load():
		mode = compatNeon
	case model.ID == "gemini-4-carbon" && model.Mode == 8 && carbonCompat.Load():
		mode = compatCarbon
	default:
		return compatOff
	}
	if c.guest || request.Feature != 0 || request.FormatOption != 0 || request.Gem != "" || request.ClientTools ||
		request.Branch || request.Conversation.Snapshot().CID != "" {
		return compatOff
	}
	task, err := catalog.Resolve(model.ID + "-task")
	if err != nil || task.Feature != FeatureTask || task.Hash != model.Hash || task.Mode != model.Mode ||
		task.Variant != model.Variant || task.thinkingLevel(ThinkingLow) != ThinkingLow {
		return compatOff
	}
	switch level := request.ThinkingLevel; level {
	case 0, ThinkingLow:
		if model.thinkingLevel(ThinkingLow) != ThinkingLow {
			return compatOff
		}
	case ThinkingMedium, ThinkingHigh:
		// 兼容请求仍使用普通 Neon。部分账号的 Task 目录只列出标准档，
		// 思考强度按普通模型的目录核对，避免把中高档替换为 Task 默认档。
		if mode != compatNeon || !slices.Contains(model.ThinkingLevels, level) {
			return compatOff
		}
	default:
		return compatOff
	}
	return mode
}

// apply 在常规载荷构造完成后写入 gemini-web2api-go 的兼容参数。第 79 槽和
// 请求头沿用账号目录解析出的实际模式与 hash，不以 Task 模型替换用户选择的模型。
func (mode chatCompat) apply(inner []any) {
	switch mode {
	case compatNeon:
		inner[49] = int(FeatureTask)
	case compatCarbon:
		inner[6] = []any{1}
		inner[30] = []any{}
		inner[49] = int(FeatureTask)
		inner[68] = 2
		inner[83] = 1
		inner[91] = 1
		inner[96] = 1
		inner[98] = 1
	}
}
