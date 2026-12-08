package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/lumenapi/lumenapi/internal/protocol/apicompat"
)

// geminiToChat 把 Gemini generateContent 请求转成 Chat Completions,再把响应转回 Gemini 格式。
// 支持文本、图片、函数调用与函数响应、系统指令、常用生成参数和流式输出。
type geminiToChat struct {
	model  string
	stream bool
}

type geminiPart struct {
	Text       string `json:"text,omitempty"`
	Thought    bool   `json:"thought,omitempty"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData,omitempty"`
	FunctionCall *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall,omitempty"`
	FunctionResponse *struct {
		Name     string          `json:"name"`
		Response json.RawMessage `json:"response"`
	} `json:"functionResponse,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role"`
	Parts []geminiPart `json:"parts"`
}

type geminiRequest struct {
	Contents          []geminiContent `json:"contents"`
	SystemInstruction *geminiContent  `json:"systemInstruction"`
	SystemInstrSnake  *geminiContent  `json:"system_instruction"`
	GenerationConfig  struct {
		Temperature     *float64 `json:"temperature"`
		TopP            *float64 `json:"topP"`
		MaxOutputTokens *int     `json:"maxOutputTokens"`
		StopSequences   []string `json:"stopSequences"`
		ResponseMime    string   `json:"responseMimeType"`
	} `json:"generationConfig"`
	Tools []struct {
		FunctionDeclarations []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"functionDeclarations"`
	} `json:"tools"`
}

func (t *geminiToChat) Request(body []byte) ([]byte, error) {
	var req geminiRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("请求体不是有效的 Gemini 请求")
	}
	chat := apicompat.ChatCompletionsRequest{
		Model: t.model, Stream: t.stream,
		Temperature: req.GenerationConfig.Temperature, TopP: req.GenerationConfig.TopP,
		MaxTokens: req.GenerationConfig.MaxOutputTokens,
	}
	if t.stream {
		chat.StreamOptions = &apicompat.ChatStreamOptions{IncludeUsage: true}
	}
	if len(req.GenerationConfig.StopSequences) > 0 {
		chat.Stop, _ = json.Marshal(req.GenerationConfig.StopSequences)
	}
	if req.GenerationConfig.ResponseMime == "application/json" {
		chat.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
	}

	sys := req.SystemInstruction
	if sys == nil {
		sys = req.SystemInstrSnake
	}
	if sys != nil {
		var text []string
		for _, p := range sys.Parts {
			if p.Text != "" {
				text = append(text, p.Text)
			}
		}
		if len(text) > 0 {
			chat.Messages = append(chat.Messages, chatText("system", strings.Join(text, "\n")))
		}
	}

	pending := map[string][]string{} // 函数名 → 尚未收到响应的调用 ID
	callSeq := 0
	for _, c := range req.Contents {
		role := "user"
		if c.Role == "model" {
			role = "assistant"
		}
		var parts []apicompat.ChatContentPart
		var calls []apicompat.ChatToolCall
		var toolMsgs []apicompat.ChatMessage
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				callSeq++
				id := fmt.Sprintf("call_%d", callSeq)
				pending[p.FunctionCall.Name] = append(pending[p.FunctionCall.Name], id)
				args := string(p.FunctionCall.Args)
				if args == "" || args == "null" {
					args = "{}"
				}
				calls = append(calls, apicompat.ChatToolCall{ID: id, Type: "function", Function: apicompat.ChatFunctionCall{Name: p.FunctionCall.Name, Arguments: args}})
			case p.FunctionResponse != nil:
				id := fmt.Sprintf("call_%s", p.FunctionResponse.Name)
				if q := pending[p.FunctionResponse.Name]; len(q) > 0 {
					id, pending[p.FunctionResponse.Name] = q[0], q[1:]
				}
				content := string(p.FunctionResponse.Response)
				if content == "" {
					content = "{}"
				}
				m := chatText("tool", content)
				m.ToolCallID = id
				toolMsgs = append(toolMsgs, m)
			case p.InlineData != nil:
				parts = append(parts, apicompat.ChatContentPart{Type: "image_url", ImageURL: &apicompat.ChatImageURL{URL: "data:" + p.InlineData.MimeType + ";base64," + p.InlineData.Data}})
			case p.Text != "" && !p.Thought:
				parts = append(parts, apicompat.ChatContentPart{Type: "text", Text: p.Text})
			}
		}
		chat.Messages = append(chat.Messages, toolMsgs...)
		if len(parts) == 0 && len(calls) == 0 {
			continue
		}
		msg := apicompat.ChatMessage{Role: role, ToolCalls: calls}
		msg.Content = contentOf(parts)
		chat.Messages = append(chat.Messages, msg)
	}

	for _, tool := range req.Tools {
		for _, fn := range tool.FunctionDeclarations {
			chat.Tools = append(chat.Tools, apicompat.ChatTool{Type: "function", Function: &apicompat.ChatFunction{
				Name: fn.Name, Description: fn.Description, Parameters: lowerSchemaTypes(fn.Parameters),
			}})
		}
	}
	return json.Marshal(chat)
}

func chatText(role, text string) apicompat.ChatMessage {
	raw, _ := json.Marshal(text)
	return apicompat.ChatMessage{Role: role, Content: raw}
}

// contentOf 只有文本时输出字符串,含图片时输出内容数组。
func contentOf(parts []apicompat.ChatContentPart) json.RawMessage {
	if len(parts) == 0 {
		return nil
	}
	allText := true
	var sb strings.Builder
	for _, p := range parts {
		if p.Type != "text" {
			allText = false
			break
		}
		sb.WriteString(p.Text)
	}
	if allText {
		raw, _ := json.Marshal(sb.String())
		return raw
	}
	raw, _ := json.Marshal(parts)
	return raw
}

// lowerSchemaTypes 把 Gemini 的大写类型名(OBJECT、STRING)改成 JSON Schema 的小写。
func lowerSchemaTypes(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any)
	walk = func(n any) {
		switch t := n.(type) {
		case map[string]any:
			for k, c := range t {
				if s, ok := c.(string); ok && k == "type" {
					t[k] = strings.ToLower(s)
				}
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	out, _ := json.Marshal(v)
	return out
}

var finishReasons = map[string]string{"stop": "STOP", "length": "MAX_TOKENS", "tool_calls": "STOP", "content_filter": "SAFETY"}

func geminiFinish(reason string) string {
	if r, ok := finishReasons[reason]; ok {
		return r
	}
	return "STOP"
}

func geminiUsage(u *apicompat.ChatUsage) map[string]any {
	if u == nil {
		return nil
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	m := map[string]any{"promptTokenCount": u.PromptTokens, "candidatesTokenCount": u.CompletionTokens, "totalTokenCount": total}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		m["cachedContentTokenCount"] = u.PromptTokensDetails.CachedTokens
	}
	return m
}

func geminiCallPart(name, args string) map[string]any {
	var parsed any = map[string]any{}
	if args != "" {
		_ = json.Unmarshal([]byte(args), &parsed)
	}
	return map[string]any{"functionCall": map[string]any{"name": name, "args": parsed}}
}

func (t *geminiToChat) Response(body []byte) ([]byte, error) {
	var resp apicompat.ChatCompletionsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("上游响应不是有效的 Chat Completions 响应")
	}
	var parts []map[string]any
	finish := "STOP"
	if len(resp.Choices) > 0 {
		msg := resp.Choices[0].Message
		var text string
		if json.Unmarshal(msg.Content, &text) == nil && text != "" {
			parts = append(parts, map[string]any{"text": text})
		}
		for _, c := range msg.ToolCalls {
			parts = append(parts, geminiCallPart(c.Function.Name, c.Function.Arguments))
		}
		finish = geminiFinish(resp.Choices[0].FinishReason)
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	out := map[string]any{
		"candidates":   []any{map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "finishReason": finish, "index": 0}},
		"modelVersion": t.model,
	}
	if u := geminiUsage(resp.Usage); u != nil {
		out["usageMetadata"] = u
	}
	return json.Marshal(out)
}

func (t *geminiToChat) Stream() streamConv {
	return &geminiStream{model: t.model, calls: map[int]*pendingCall{}}
}

type pendingCall struct{ name, args string }

type geminiStream struct {
	model  string
	calls  map[int]*pendingCall
	order  []int
	finish string
	usage  *apicompat.ChatUsage
}

func (s *geminiStream) chunk(parts []map[string]any, finish string, usage map[string]any) string {
	cand := map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "index": 0}
	if finish != "" {
		cand["finishReason"] = finish
	}
	out := map[string]any{"candidates": []any{cand}, "modelVersion": s.model}
	if usage != nil {
		out["usageMetadata"] = usage
	}
	b, _ := json.Marshal(out)
	return "data: " + string(b) + "\n\n"
}

func (s *geminiStream) Feed(ev sseEvent) []string {
	if ev.Data == "" || ev.Data == "[DONE]" {
		return nil
	}
	var c apicompat.ChatCompletionsChunk
	if json.Unmarshal([]byte(ev.Data), &c) != nil {
		return nil
	}
	if c.Usage != nil {
		s.usage = c.Usage
	}
	var out []string
	for _, ch := range c.Choices {
		if ch.Delta.Content != nil && *ch.Delta.Content != "" {
			out = append(out, s.chunk([]map[string]any{{"text": *ch.Delta.Content}}, "", nil))
		}
		for _, tc := range ch.Delta.ToolCalls {
			idx := 0
			if tc.Index != nil {
				idx = *tc.Index
			}
			p, ok := s.calls[idx]
			if !ok {
				p = &pendingCall{}
				s.calls[idx] = p
				s.order = append(s.order, idx)
			}
			if tc.Function.Name != "" {
				p.name = tc.Function.Name
			}
			p.args += tc.Function.Arguments
		}
		if ch.FinishReason != nil {
			s.finish = geminiFinish(*ch.FinishReason)
		}
	}
	return out
}

// Finish 输出最后一块:未发送的函数调用、结束原因和用量。
func (s *geminiStream) Finish() []string {
	var parts []map[string]any
	for _, idx := range s.order {
		parts = append(parts, geminiCallPart(s.calls[idx].name, s.calls[idx].args))
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	finish := s.finish
	if finish == "" {
		finish = "STOP"
	}
	return []string{s.chunk(parts, finish, geminiUsage(s.usage))}
}
