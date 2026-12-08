package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/lumenapi/lumenapi/internal/protocol/apicompat"
)

// 协议名:客户端入口和上游接口都使用这组名字。
const (
	protoChat      = "openai-chat"
	protoResponses = "responses"
	protoAnthropic = "anthropic"
	protoGemini    = "gemini"
)

var upstreamPaths = map[string]string{
	protoChat:      "/v1/chat/completions",
	protoResponses: "/v1/responses",
	protoAnthropic: "/v1/messages",
}

// streamConv 把上游的一个 SSE 事件转成要写给客户端的 SSE 文本。
type streamConv interface {
	Feed(ev sseEvent) []string
	Finish() []string
}

// transcoder 在客户端协议与上游协议之间转换一次请求及其响应。
type transcoder interface {
	Request(body []byte) ([]byte, error)
	Response(body []byte) ([]byte, error)
	Stream() streamConv
}

// plan 描述一次请求怎么送到上游:用哪个协议的路径,以及是否需要转换。
type plan struct {
	upstream string     // 上游协议
	tc       transcoder // nil 表示原样透传
}

func modelFamily(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.HasPrefix(m, "claude"):
		return "claude"
	case strings.HasPrefix(m, "gemini"):
		return "gemini"
	}
	return "openai"
}

// choosePlan 按模型家族选择上游的原生协议,客户端协议不同时挑选转换路径。
//
//	claude 模型 → 上游用 Anthropic Messages
//	gemini 模型 → Gemini 客户端透传,其余协议走上游的 Chat Completions
//	其他模型    → Chat / Responses 客户端透传,其余协议走 Chat Completions
func choosePlan(client, model string, stream bool) (plan, error) {
	switch modelFamily(model) {
	case "claude":
		switch client {
		case protoAnthropic:
			return plan{upstream: protoAnthropic}, nil
		case protoResponses:
			return plan{upstream: protoAnthropic, tc: &responsesToAnthropic{model: model}}, nil
		case protoChat:
			return plan{upstream: protoAnthropic, tc: compose(&chatToResponses{model: model}, &responsesToAnthropic{model: model})}, nil
		case protoGemini:
			return plan{upstream: protoAnthropic, tc: compose(&geminiToChat{model: model, stream: stream},
				compose(&chatToResponses{model: model}, &responsesToAnthropic{model: model}))}, nil
		}
	case "gemini":
		switch client {
		case protoGemini:
			return plan{upstream: protoGemini}, nil
		case protoChat:
			return plan{upstream: protoChat}, nil
		case protoAnthropic:
			return plan{upstream: protoChat, tc: &anthropicToChat{model: model}}, nil
		case protoResponses:
			return plan{upstream: protoChat, tc: &responsesToChat{model: model}}, nil
		}
	default:
		switch client {
		case protoChat, protoResponses:
			return plan{upstream: client}, nil
		case protoAnthropic:
			return plan{upstream: protoChat, tc: &anthropicToChat{model: model}}, nil
		case protoGemini:
			return plan{upstream: protoChat, tc: &geminiToChat{model: model, stream: stream}}, nil
		}
	}
	return plan{}, fmt.Errorf("不支持的协议 %q", client)
}

// ---- 串联 ------------------------------------------------------------------

type composed struct{ outer, inner transcoder }

// compose 把"客户端→中间协议"与"中间协议→上游"两个转换器串成一个。
func compose(outer, inner transcoder) transcoder { return &composed{outer: outer, inner: inner} }

func (c *composed) Request(body []byte) ([]byte, error) {
	mid, err := c.outer.Request(body)
	if err != nil {
		return nil, err
	}
	return c.inner.Request(mid)
}

func (c *composed) Response(body []byte) ([]byte, error) {
	mid, err := c.inner.Response(body)
	if err != nil {
		return nil, err
	}
	return c.outer.Response(mid)
}

func (c *composed) Stream() streamConv {
	return &composedStream{outer: c.outer.Stream(), inner: c.inner.Stream()}
}

type composedStream struct{ outer, inner streamConv }

func (s *composedStream) pass(texts []string) []string {
	var out []string
	for _, t := range texts {
		for _, ev := range parseSSEText(t) {
			out = append(out, s.outer.Feed(ev)...)
		}
	}
	return out
}

func (s *composedStream) Feed(ev sseEvent) []string { return s.pass(s.inner.Feed(ev)) }

func (s *composedStream) Finish() []string {
	out := s.pass(s.inner.Finish())
	return append(out, s.outer.Finish()...)
}

// ---- Anthropic 客户端 → Chat Completions 上游 -------------------------------

type anthropicToChat struct{ model string }

func (t *anthropicToChat) Request(body []byte) ([]byte, error) {
	var req apicompat.AnthropicRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("请求体不是有效的 Anthropic 请求")
	}
	chat, err := apicompat.AnthropicToChatCompletionsRequest(&req)
	if err != nil {
		return nil, err
	}
	chat.Stream = req.Stream
	if req.Stream {
		chat.StreamOptions = &apicompat.ChatStreamOptions{IncludeUsage: true}
	}
	return json.Marshal(chat)
}

func (t *anthropicToChat) Response(body []byte) ([]byte, error) {
	var resp apicompat.ChatCompletionsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("上游响应不是有效的 Chat Completions 响应")
	}
	return json.Marshal(apicompat.ChatCompletionsResponseToAnthropic(&resp, t.model))
}

func (t *anthropicToChat) Stream() streamConv {
	return &anthropicFromChatStream{state: apicompat.NewChatCompletionsToAnthropicStreamState(t.model)}
}

type anthropicFromChatStream struct {
	state *apicompat.ChatCompletionsToAnthropicStreamState
}

func (s *anthropicFromChatStream) Feed(ev sseEvent) []string {
	if ev.Data == "" || ev.Data == "[DONE]" {
		return nil
	}
	var chunk apicompat.ChatCompletionsChunk
	if json.Unmarshal([]byte(ev.Data), &chunk) != nil {
		return nil
	}
	return anthropicSSE(apicompat.ChatCompletionsChunkToAnthropicEvents(&chunk, s.state))
}

func (s *anthropicFromChatStream) Finish() []string {
	return anthropicSSE(apicompat.FinalizeChatCompletionsAnthropicStream(s.state))
}

func anthropicSSE(events []apicompat.AnthropicStreamEvent) []string {
	var out []string
	for _, e := range events {
		if s, err := apicompat.ResponsesAnthropicEventToSSE(e); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func responsesSSE(events []apicompat.ResponsesStreamEvent) []string {
	var out []string
	for _, e := range events {
		if s, err := apicompat.ResponsesEventToSSE(e); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func chatSSE(chunks []apicompat.ChatCompletionsChunk) []string {
	var out []string
	for _, c := range chunks {
		if s, err := apicompat.ChatChunkToSSE(c); err == nil {
			out = append(out, s)
		}
	}
	return out
}

// ---- Responses 客户端 → Chat Completions 上游 -------------------------------

type responsesToChat struct {
	model          string
	customTools    map[string]bool
	functionTools  map[string]bool
	namespaceTools map[string]apicompat.NamespacedToolName
	toolSearch     bool
}

func (t *responsesToChat) Request(body []byte) ([]byte, error) {
	var req apicompat.ResponsesRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("请求体不是有效的 Responses 请求")
	}
	if tools, err := apicompat.EffectiveResponsesTools(&req); err == nil {
		t.customTools = apicompat.CustomToolNames(tools)
		t.functionTools = apicompat.FunctionToolNames(tools)
		t.namespaceTools = apicompat.NamespaceToolNames(tools)
		t.toolSearch = apicompat.HasToolSearchTool(tools)
	}
	chat, err := apicompat.ResponsesToChatCompletionsRequest(&req)
	if err != nil {
		return nil, err
	}
	chat.Stream = req.Stream
	if req.Stream {
		chat.StreamOptions = &apicompat.ChatStreamOptions{IncludeUsage: true}
	}
	return json.Marshal(chat)
}

func (t *responsesToChat) Response(body []byte) ([]byte, error) {
	var resp apicompat.ChatCompletionsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("上游响应不是有效的 Chat Completions 响应")
	}
	return json.Marshal(apicompat.ChatCompletionsResponseToResponses(&resp, t.model, t.customTools, t.functionTools, t.toolSearch, t.namespaceTools))
}

func (t *responsesToChat) Stream() streamConv {
	return &responsesFromChatStream{state: apicompat.NewChatCompletionsToResponsesStreamState(t.model)}
}

type responsesFromChatStream struct {
	state *apicompat.ChatCompletionsToResponsesStreamState
}

func (s *responsesFromChatStream) Feed(ev sseEvent) []string {
	if ev.Data == "" || ev.Data == "[DONE]" {
		return nil
	}
	var chunk apicompat.ChatCompletionsChunk
	if json.Unmarshal([]byte(ev.Data), &chunk) != nil {
		return nil
	}
	return responsesSSE(apicompat.ChatCompletionsChunkToResponsesEvents(&chunk, s.state))
}

func (s *responsesFromChatStream) Finish() []string {
	return responsesSSE(apicompat.FinalizeChatCompletionsResponsesStream(s.state))
}

// ---- Responses 客户端 → Anthropic 上游 --------------------------------------

type responsesToAnthropic struct{ model string }

func (t *responsesToAnthropic) Request(body []byte) ([]byte, error) {
	var req apicompat.ResponsesRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("请求体不是有效的 Responses 请求")
	}
	out, err := apicompat.ResponsesToAnthropicRequest(&req)
	if err != nil {
		return nil, err
	}
	out.Stream = req.Stream
	return json.Marshal(out)
}

func (t *responsesToAnthropic) Response(body []byte) ([]byte, error) {
	var resp apicompat.AnthropicResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("上游响应不是有效的 Anthropic 响应")
	}
	return json.Marshal(apicompat.AnthropicToResponsesResponse(&resp))
}

func (t *responsesToAnthropic) Stream() streamConv {
	return &responsesFromAnthropicStream{state: apicompat.NewAnthropicEventToResponsesState()}
}

type responsesFromAnthropicStream struct {
	state *apicompat.AnthropicEventToResponsesState
}

func (s *responsesFromAnthropicStream) Feed(ev sseEvent) []string {
	if ev.Data == "" {
		return nil
	}
	var e apicompat.AnthropicStreamEvent
	if json.Unmarshal([]byte(ev.Data), &e) != nil {
		return nil
	}
	return responsesSSE(apicompat.AnthropicEventToResponsesEvents(&e, s.state))
}

func (s *responsesFromAnthropicStream) Finish() []string {
	return responsesSSE(apicompat.FinalizeAnthropicResponsesStream(s.state))
}

// ---- Chat Completions 客户端 → Responses 上游 -------------------------------

type chatToResponses struct {
	model        string
	includeUsage bool
}

func (t *chatToResponses) Request(body []byte) ([]byte, error) {
	var req apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("请求体不是有效的 Chat Completions 请求")
	}
	t.includeUsage = req.StreamOptions != nil && req.StreamOptions.IncludeUsage
	out, err := apicompat.ChatCompletionsToResponses(&req)
	if err != nil {
		return nil, err
	}
	out.Stream = req.Stream
	return json.Marshal(out)
}

func (t *chatToResponses) Response(body []byte) ([]byte, error) {
	var resp apicompat.ResponsesResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("上游响应不是有效的 Responses 响应")
	}
	return json.Marshal(apicompat.ResponsesToChatCompletions(&resp, t.model))
}

func (t *chatToResponses) Stream() streamConv {
	st := apicompat.NewResponsesEventToChatState()
	st.Model = t.model
	st.IncludeUsage = t.includeUsage
	return &chatFromResponsesStream{state: st}
}

type chatFromResponsesStream struct {
	state *apicompat.ResponsesEventToChatState
}

func (s *chatFromResponsesStream) Feed(ev sseEvent) []string {
	if ev.Data == "" {
		return nil
	}
	var e apicompat.ResponsesStreamEvent
	if json.Unmarshal([]byte(ev.Data), &e) != nil {
		return nil
	}
	return chatSSE(apicompat.ResponsesEventToChatChunks(&e, s.state))
}

func (s *chatFromResponsesStream) Finish() []string {
	return append(chatSSE(apicompat.FinalizeResponsesChatStream(s.state)), "data: [DONE]\n\n")
}
