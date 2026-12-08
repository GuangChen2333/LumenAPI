package plugin

import (
	"errors"
	"fmt"
)

// PrefixChars 是流式回复在写出第一个事件前最多缓冲的文本字数,到了就交给 prefix 钩子判断。
const PrefixChars = 400

// prefix 钩子被调用的原因(ctx.trigger):缓冲满、模型要调用工具、回复结束、流提前结束。
const (
	TriggerLength   = "length"
	TriggerToolCall = "tool_call"
	TriggerFinish   = "finish"
	TriggerEnd      = "end"
)

// Retry 是 completion(非流式)和 prefix(流式)钩子返回的重新生成声明。
// 网关把 UserSuffix 拼到最后一条用户消息末尾、SystemTail 拼到系统提示末尾,再向上游重发一次。
type Retry struct {
	Reason     string `json:"reason"`
	UserSuffix string `json:"user_suffix,omitempty"`
	SystemTail string `json:"system_tail,omitempty"`
}

// parseRetry 取出钩子返回值里的 retry。没有 retry 时返回 nil;格式不对返回错误,调用方应记录后当作没有。
func parseRetry(v map[string]any) (*Retry, error) {
	raw, ok := v["retry"]
	if !ok || raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("retry 需要是对象 { reason, user_suffix?, system_tail? }")
	}
	r := &Retry{Reason: str(m["reason"]), UserSuffix: str(m["user_suffix"]), SystemTail: str(m["system_tail"])}
	if r.Reason == "" {
		return nil, errors.New("retry.reason 不能为空")
	}
	return r, nil
}

// ApplyRetry 把重试声明里的提示落到请求体上,用于重发。两项都为空时请求体不变。
func ApplyRetry(protocol string, body []byte, r Retry) ([]byte, error) {
	ops := map[string]any{}
	if r.SystemTail != "" {
		ops["system"] = map[string]any{"append": r.SystemTail}
	}
	if r.UserSuffix != "" {
		ops["messages"] = map[string]any{"lastUser": map[string]any{"suffix": r.UserSuffix}}
	}
	if len(ops) == 0 {
		return body, nil
	}
	parsed, err := ParseOps(ops)
	if err != nil {
		return nil, err
	}
	next, err := ApplyOps(protocol, body, parsed)
	if err != nil {
		return nil, fmt.Errorf("重试提示无法写入请求:%w", err)
	}
	return next, nil
}

// PrefixWindow 按流式判定的规则,从一份完整回复里取出 prefix 钩子会看到的开头和触发原因。
// 网关在回复已经完整可得时(工具调用的最终回复)用它,试运行也用它来模拟流式。
func PrefixWindow(c Completion) (text, trigger string) {
	if r := []rune(c.Text); len(r) >= PrefixChars {
		return string(r[:PrefixChars]), TriggerLength
	}
	if len(c.Calls) > 0 {
		return c.Text, TriggerToolCall
	}
	return c.Text, TriggerFinish
}

// IsFinish 判断一个客户端协议的 SSE 事件是否带有结束标记。
func IsFinish(protocol, data string) bool {
	doc, err := decodeObject([]byte(data))
	if err != nil {
		return false
	}
	switch protocol {
	case ProtoChat:
		for _, x := range asList(doc["choices"]) {
			if str(asMap(x)["finish_reason"]) != "" {
				return true
			}
		}
	case ProtoResponses:
		switch str(doc["type"]) {
		case "response.completed", "response.incomplete", "response.failed":
			return true
		}
	case ProtoAnthropic:
		return str(doc["type"]) == "message_stop" || str(asMap(doc["delta"])["stop_reason"]) != ""
	case ProtoGemini:
		for _, x := range asList(doc["candidates"]) {
			if str(asMap(x)["finishReason"]) != "" {
				return true
			}
		}
	}
	return false
}
