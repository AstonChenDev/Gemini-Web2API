package gemini

import "sync/atomic"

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

// chatCompatibility 只对已登录账号的普通低档新对话生效。先检查原始思考档位，
// 再检查目录实际可用的档位，避免账号只提供 Low 时误把高档请求送往兼容模式。
func (c *Client) chatCompatibility(catalog ModelCatalog, model Model, request GenerateRequest) chatCompat {
	var mode chatCompat
	switch {
	case model.ID == "gemini-4-neon" && model.Mode == 3 && neonCompat.Load():
		mode = compatNeon
	case model.ID == "gemini-4-carbon" && model.Mode == 8 && carbonCompat.Load():
		mode = compatCarbon
	default:
		return compatOff
	}
	if c.guest || request.Feature != 0 || request.FormatOption != 0 || request.Gem != "" || request.ClientTools ||
		request.Branch || request.Conversation.Snapshot().CID != "" ||
		(request.ThinkingLevel != 0 && request.ThinkingLevel != ThinkingLow) {
		return compatOff
	}
	if level := model.thinkingLevel(request.ThinkingLevel); level != 0 && level != ThinkingLow {
		return compatOff
	}
	task, err := catalog.Resolve(model.ID + "-task")
	if err != nil || task.Feature != FeatureTask || task.Hash != model.Hash || task.Mode != model.Mode ||
		task.Variant != model.Variant || task.thinkingLevel(ThinkingLow) != ThinkingLow {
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
