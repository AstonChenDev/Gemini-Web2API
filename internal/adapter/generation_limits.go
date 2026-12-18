package adapter

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
)

var modelGenerationLimits atomic.Value // map[string]config.GenerationLimits

// SetModelGenerationLimits 原子替换整份模型设置。账号重试和备用请求继续使用生成开始时的策略。
func SetModelGenerationLimits(limits map[string]config.GenerationLimits) {
	modelGenerationLimits.Store(maps.Clone(limits))
}

type generationLimits struct {
	firstEvent, firstText, idle time.Duration
	switches, regenerations     int
}

// limitsForModel 在 MODEL_MAPPING 解析后调用。没有覆盖项的字段沿用现有全局设置。
func limitsForModel(model string) generationLimits {
	limits := generationLimits{
		firstEvent:    time.Duration(firstEventTimeout.Load()),
		switches:      int(accountSwitches.Load()),
		regenerations: 3,
	}
	byModel, _ := modelGenerationLimits.Load().(map[string]config.GenerationLimits)
	var override config.GenerationLimits
	for _, id := range gemini.ModelPolicyKeys(model) {
		if value, ok := byModel[id]; ok {
			override = value
			break
		}
	}
	if override.FirstEventTimeout != nil {
		limits.firstEvent = time.Duration(*override.FirstEventTimeout) * time.Second
	}
	limits.firstText = time.Duration(override.FirstTextTimeout) * time.Second
	limits.idle = time.Duration(override.StreamIdleTimeout) * time.Second
	if override.MaxAccountSwitches != nil {
		limits.switches = *override.MaxAccountSwitches
	}
	if override.MaxRegenerations != nil {
		limits.regenerations = *override.MaxRegenerations
	}
	return limits
}

// attemptTimeout 标记本地计时器触发的 504，区分上游错误、客户端取消与备用请求落败。
type attemptTimeout struct {
	message string
}

func (e *attemptTimeout) Error() string { return e.message }

func (e *attemptTimeout) protocolError() error {
	return &gemini.ProtocolError{
		HTTPStatus: http.StatusGatewayTimeout, Code: http.StatusGatewayTimeout,
		Message: e.message, Retryable: true, Cause: e,
	}
}

// attemptClock 只在一次账号尝试内使用。首事件和首正文从取得账号同时计时，
// 首事件之后另计相邻内容的间隔，覆盖断流恢复期间的等待。心跳与用量不续期。
type attemptClock struct {
	mu                sync.Mutex
	cancel            context.CancelCauseFunc
	event, text, idle *time.Timer
	last              time.Time
	idleLimit         time.Duration
}

func startAttemptClock(limits generationLimits, cancel context.CancelCauseFunc) *attemptClock {
	if limits.firstEvent == 0 && limits.firstText == 0 && limits.idle == 0 {
		return nil
	}
	c := &attemptClock{cancel: cancel, idleLimit: limits.idle}
	c.mu.Lock()
	defer c.mu.Unlock()
	arm := func(timer **time.Timer, timeout time.Duration, message string) {
		if timeout <= 0 {
			return
		}
		*timer = time.AfterFunc(timeout, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if *timer != nil {
				cancel(&attemptTimeout{fmt.Sprintf(message, timeout)})
			}
		})
	}
	arm(&c.event, limits.firstEvent, "上游 %s 没有返回首个事件，超过 FIRST_EVENT_TIMEOUT")
	arm(&c.text, limits.firstText, "上游 %s 没有返回首段正文，超过 FIRST_TEXT_TIMEOUT")
	return c
}

// checkIdle 仅在到达检查点时重排计时器，避免每个流式分片都创建或重置定时器。
func (c *attemptClock) checkIdle() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idle == nil {
		return
	}
	if remaining := c.idleLimit - time.Since(c.last); remaining > 0 {
		c.idle.Reset(remaining)
		return
	}
	c.cancel(&attemptTimeout{fmt.Sprintf("上游 %s 没有新内容，超过 STREAM_IDLE_TIMEOUT", c.idleLimit)})
}

// content 只接收主候选的内容事件。思考、空白与其他类型的事件不能结束等待正文。
func (c *attemptClock) content(event gemini.Event) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.event != nil {
		c.event.Stop()
		c.event = nil
	}
	if c.text != nil && event.Kind == gemini.EventText && (strings.TrimSpace(event.Delta) != "" || strings.TrimSpace(event.Snapshot) != "") {
		c.text.Stop()
		c.text = nil
	}
	if c.idleLimit > 0 {
		c.last = time.Now()
		if c.idle == nil {
			c.idle = time.AfterFunc(c.idleLimit, c.checkIdle)
		}
	}
}

// stop 与超时回调串行，避免成功或取消后仍由过期的回调中止本次尝试。
func (c *attemptClock) stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, timer := range []*time.Timer{c.event, c.text, c.idle} {
		if timer != nil {
			timer.Stop()
		}
	}
	c.event, c.text, c.idle = nil, nil, nil
}
