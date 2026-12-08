package plugin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Call 是模型发起的一次工具调用。
type Call struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args any    `json:"args"`
}

// Completion 是一次回复的归一化内容。
type Completion struct {
	Text         string `json:"text"`
	Thinking     string `json:"thinking"`
	Calls        []Call `json:"toolCalls"`
	FinishReason string `json:"finishReason"`
}

// Tokens 是生成回复时用到的用量,只用于填充响应里的 usage 字段。
type Tokens struct{ Input, Output int64 }

func parseArgs(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if strings.TrimSpace(s) == "" {
		return map[string]any{}
	}
	var out any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return s
	}
	return out
}

func argString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := encodeJSON(v)
	return string(b)
}

// ReadCompletion 从非流式响应里取出文本、思考、工具调用和结束原因。
func ReadCompletion(protocol string, body []byte) (Completion, error) {
	doc, err := decodeObject(body)
	if err != nil {
		return Completion{}, err
	}
	var c Completion
	switch protocol {
	case ProtoChat:
		choices := asList(doc["choices"])
		if len(choices) == 0 {
			return c, nil
		}
		choice := asMap(choices[0])
		msg := asMap(choice["message"])
		c.Text = textOf(msg["content"])
		c.Thinking = str(firstOf(msg, "reasoning_content", "reasoning"))
		c.FinishReason = str(choice["finish_reason"])
		for _, x := range asList(msg["tool_calls"]) {
			t := asMap(x)
			fn := asMap(t["function"])
			c.Calls = append(c.Calls, Call{ID: str(t["id"]), Name: str(fn["name"]), Args: parseArgs(fn["arguments"])})
		}
	case ProtoResponses:
		for _, x := range asList(doc["output"]) {
			it := asMap(x)
			switch str(it["type"]) {
			case "message":
				c.Text += textOf(it["content"])
			case "reasoning":
				for _, s := range asList(it["summary"]) {
					c.Thinking += str(asMap(s)["text"])
				}
			case "function_call":
				c.Calls = append(c.Calls, Call{ID: str(it["call_id"]), Name: str(it["name"]), Args: parseArgs(it["arguments"])})
			}
		}
		c.FinishReason = "stop"
		if len(c.Calls) > 0 {
			c.FinishReason = "tool_calls"
		} else if r := str(asMap(doc["incomplete_details"])["reason"]); r != "" {
			c.FinishReason = r
		}
	case ProtoAnthropic:
		for _, x := range asList(doc["content"]) {
			b := asMap(x)
			switch str(b["type"]) {
			case "text":
				c.Text += str(b["text"])
			case "thinking":
				c.Thinking += str(b["thinking"])
			case "tool_use":
				c.Calls = append(c.Calls, Call{ID: str(b["id"]), Name: str(b["name"]), Args: b["input"]})
			}
		}
		c.FinishReason = str(doc["stop_reason"])
	case ProtoGemini:
		cands := asList(doc["candidates"])
		if len(cands) == 0 {
			return c, nil
		}
		cand := asMap(cands[0])
		c.FinishReason = str(cand["finishReason"])
		for i, x := range asList(asMap(cand["content"])["parts"]) {
			p := asMap(x)
			if t, ok := p["text"].(string); ok {
				if p["thought"] == true {
					c.Thinking += t
				} else {
					c.Text += t
				}
			}
			if fc := asMap(firstOf(p, "functionCall", "function_call")); fc != nil {
				c.Calls = append(c.Calls, Call{ID: fmt.Sprintf("call_%d", i), Name: str(fc["name"]), Args: fc["args"]})
			}
		}
	default:
		return c, fmt.Errorf("不支持的协议 %q", protocol)
	}
	return c, nil
}

// ReplaceText 把响应里的回复文本换成 text:第一个文本位置写入新文本,其余文本位置清空。
func ReplaceText(protocol string, body []byte, text string) ([]byte, error) {
	doc, err := decodeObject(body)
	if err != nil {
		return nil, err
	}
	switch protocol {
	case ProtoChat:
		if choices := asList(doc["choices"]); len(choices) > 0 {
			asMap(asMap(choices[0])["message"])["content"] = text
		}
	case ProtoResponses:
		done := false
		for _, x := range asList(doc["output"]) {
			it := asMap(x)
			if str(it["type"]) != "message" {
				continue
			}
			parts := asList(it["content"])
			kept := make([]any, 0, len(parts))
			for _, y := range parts {
				p := asMap(y)
				if !isTextPart(p) {
					kept = append(kept, y)
				} else if !done {
					p["text"] = text
					done = true
					kept = append(kept, y)
				}
			}
			it["content"] = kept
		}
	case ProtoAnthropic:
		done := false
		blocks := asList(doc["content"])
		kept := make([]any, 0, len(blocks))
		for _, y := range blocks {
			b := asMap(y)
			if str(b["type"]) != "text" {
				kept = append(kept, y)
			} else if !done {
				b["text"] = text
				done = true
				kept = append(kept, y)
			}
		}
		doc["content"] = kept
	case ProtoGemini:
		if cands := asList(doc["candidates"]); len(cands) > 0 {
			content := asMap(asMap(cands[0])["content"])
			done := false
			parts := asList(content["parts"])
			kept := make([]any, 0, len(parts))
			for _, y := range parts {
				p := asMap(y)
				if !isTextPart(p) {
					kept = append(kept, y)
				} else if !done {
					p["text"] = text
					done = true
					kept = append(kept, y)
				}
			}
			content["parts"] = kept
		}
	}
	return encodeJSON(doc)
}

// DisableStream 去掉请求体里的流式开关,用于工具调用时在内部逐轮请求。
func DisableStream(protocol string, body []byte) ([]byte, error) {
	doc, err := decodeObject(body)
	if err != nil {
		return nil, err
	}
	if protocol != ProtoGemini {
		doc["stream"] = false
		delete(doc, "stream_options")
	}
	return encodeJSON(doc)
}

// ---- 工具调用轮次 -----------------------------------------------------------

// ToolResult 是一次注入工具的执行结果。
type ToolResult struct {
	Call    Call
	Content string
	IsError bool
}

// AppendToolRound 把"模型的这一轮回复(只保留注入工具的调用)+ 工具结果"追加到请求体里,用来发起下一轮。
// 回复里属于客户端自己工具的调用被丢弃,由模型在拿到结果后重新发起。
func AppendToolRound(protocol string, reqBody, respBody []byte, results []ToolResult) ([]byte, error) {
	req, err := decodeObject(reqBody)
	if err != nil {
		return nil, err
	}
	resp, err := decodeObject(respBody)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, r := range results {
		mine[r.Call.ID] = true
	}
	switch protocol {
	case ProtoChat:
		choices := asList(resp["choices"])
		if len(choices) == 0 {
			return nil, fmt.Errorf("响应里没有 choices")
		}
		msg := asMap(asMap(choices[0])["message"])
		var calls []any
		for _, x := range asList(msg["tool_calls"]) {
			if mine[str(asMap(x)["id"])] {
				calls = append(calls, x)
			}
		}
		msg["tool_calls"] = calls
		msgs := append(asList(req["messages"]), msg)
		for _, r := range results {
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": r.Call.ID, "content": resultText(r)})
		}
		req["messages"] = msgs
	case ProtoAnthropic:
		var blocks []any
		for _, x := range asList(resp["content"]) {
			b := asMap(x)
			if str(b["type"]) == "tool_use" && !mine[str(b["id"])] {
				continue
			}
			blocks = append(blocks, x)
		}
		var res []any
		for _, r := range results {
			tr := map[string]any{"type": "tool_result", "tool_use_id": r.Call.ID, "content": r.Content}
			if r.IsError {
				tr["is_error"] = true
			}
			res = append(res, tr)
		}
		req["messages"] = append(asList(req["messages"]),
			map[string]any{"role": "assistant", "content": blocks},
			map[string]any{"role": "user", "content": res})
	case ProtoResponses:
		input := asList(req["input"])
		if s, ok := req["input"].(string); ok {
			input = []any{map[string]any{"type": "message", "role": "user", "content": s}}
		}
		for _, x := range asList(resp["output"]) {
			it := asMap(x)
			if str(it["type"]) == "function_call" && !mine[str(it["call_id"])] {
				continue
			}
			input = append(input, x)
		}
		for _, r := range results {
			input = append(input, map[string]any{"type": "function_call_output", "call_id": r.Call.ID, "output": resultText(r)})
		}
		req["input"] = input
	case ProtoGemini:
		cands := asList(resp["candidates"])
		if len(cands) == 0 {
			return nil, fmt.Errorf("响应里没有 candidates")
		}
		var parts []any
		for i, x := range asList(asMap(asMap(cands[0])["content"])["parts"]) {
			p := asMap(x)
			if firstOf(p, "functionCall", "function_call") != nil && !mine[fmt.Sprintf("call_%d", i)] {
				continue
			}
			parts = append(parts, x)
		}
		var rparts []any
		for _, r := range results {
			var obj any = map[string]any{"result": resultText(r)}
			if !r.IsError {
				var parsed map[string]any
				if json.Unmarshal([]byte(r.Content), &parsed) == nil && parsed != nil {
					obj = parsed
				}
			}
			rparts = append(rparts, map[string]any{"functionResponse": map[string]any{"name": r.Call.Name, "response": obj}})
		}
		req["contents"] = append(asList(req["contents"]),
			map[string]any{"role": "model", "parts": parts},
			map[string]any{"role": "user", "parts": rparts})
	default:
		return nil, fmt.Errorf("不支持的协议 %q", protocol)
	}
	return encodeJSON(req)
}

func resultText(r ToolResult) string {
	if r.IsError {
		return "Error: " + r.Content
	}
	return r.Content
}

// ---- 构造响应 ---------------------------------------------------------------

func randID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func finishFor(protocol string, c Completion) string {
	fr := c.FinishReason
	switch protocol {
	case ProtoChat:
		if fr == "" || fr == "end_turn" || fr == "STOP" {
			fr = "stop"
		}
		if len(c.Calls) > 0 {
			fr = "tool_calls"
		}
	case ProtoAnthropic:
		if fr == "" || fr == "stop" {
			fr = "end_turn"
		}
		if len(c.Calls) > 0 {
			fr = "tool_use"
		}
	case ProtoGemini:
		if fr == "" || fr == "stop" || fr == "end_turn" {
			fr = "STOP"
		}
	}
	return fr
}

// BuildResponse 按客户端协议生成一份非流式响应。
func BuildResponse(protocol, model string, c Completion, u Tokens) []byte {
	now := time.Now().Unix()
	var doc map[string]any
	switch protocol {
	case ProtoChat:
		msg := map[string]any{"role": "assistant", "content": c.Text}
		if c.Text == "" && len(c.Calls) > 0 {
			msg["content"] = nil
		}
		if len(c.Calls) > 0 {
			var tcs []any
			for _, call := range c.Calls {
				tcs = append(tcs, map[string]any{"id": call.ID, "type": "function", "function": map[string]any{"name": call.Name, "arguments": argString(call.Args)}})
			}
			msg["tool_calls"] = tcs
		}
		doc = map[string]any{
			"id": randID("chatcmpl-"), "object": "chat.completion", "created": now, "model": model,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finishFor(protocol, c)}},
			"usage":   map[string]any{"prompt_tokens": u.Input, "completion_tokens": u.Output, "total_tokens": u.Input + u.Output},
		}
	case ProtoResponses:
		var out []any
		if c.Text != "" || len(c.Calls) == 0 {
			out = append(out, map[string]any{"type": "message", "id": randID("msg_"), "role": "assistant", "status": "completed",
				"content": []any{map[string]any{"type": "output_text", "text": c.Text, "annotations": []any{}}}})
		}
		for _, call := range c.Calls {
			out = append(out, map[string]any{"type": "function_call", "id": randID("fc_"), "call_id": call.ID, "name": call.Name, "arguments": argString(call.Args), "status": "completed"})
		}
		doc = map[string]any{
			"id": randID("resp_"), "object": "response", "created_at": now, "status": "completed", "model": model, "output": out,
			"usage": map[string]any{"input_tokens": u.Input, "output_tokens": u.Output, "total_tokens": u.Input + u.Output},
		}
	case ProtoAnthropic:
		var blocks []any
		if c.Text != "" || len(c.Calls) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": c.Text})
		}
		for _, call := range c.Calls {
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": call.Args})
		}
		doc = map[string]any{
			"id": randID("msg_"), "type": "message", "role": "assistant", "model": model, "content": blocks,
			"stop_reason": finishFor(protocol, c), "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": u.Input, "output_tokens": u.Output},
		}
	case ProtoGemini:
		doc = map[string]any{
			"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": geminiParts(c)}, "finishReason": finishFor(protocol, c), "index": 0}},
			"usageMetadata": map[string]any{"promptTokenCount": u.Input, "candidatesTokenCount": u.Output, "totalTokenCount": u.Input + u.Output},
			"modelVersion":  model,
		}
	}
	b, _ := encodeJSON(doc)
	return b
}

func geminiParts(c Completion) []any {
	var parts []any
	if c.Text != "" || len(c.Calls) == 0 {
		parts = append(parts, map[string]any{"text": c.Text})
	}
	for _, call := range c.Calls {
		parts = append(parts, map[string]any{"functionCall": map[string]any{"name": call.Name, "args": call.Args}})
	}
	return parts
}

func sse(event string, v any) string {
	b, _ := encodeJSON(v)
	if event == "" {
		return "data: " + string(b) + "\n\n"
	}
	return "event: " + event + "\ndata: " + string(b) + "\n\n"
}

// BuildStream 按客户端协议把一份完整回复生成为 SSE 文本(一次性发出)。
func BuildStream(protocol, model string, c Completion, u Tokens) string {
	now := time.Now().Unix()
	var sb strings.Builder
	switch protocol {
	case ProtoChat:
		id := randID("chatcmpl-")
		chunk := func(delta map[string]any, finish any) string {
			return sse("", map[string]any{"id": id, "object": "chat.completion.chunk", "created": now, "model": model,
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		}
		sb.WriteString(chunk(map[string]any{"role": "assistant", "content": ""}, nil))
		if c.Text != "" {
			sb.WriteString(chunk(map[string]any{"content": c.Text}, nil))
		}
		for i, call := range c.Calls {
			sb.WriteString(chunk(map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": call.ID, "type": "function",
				"function": map[string]any{"name": call.Name, "arguments": argString(call.Args)}}}}, nil))
		}
		sb.WriteString(chunk(map[string]any{}, finishFor(protocol, c)))
		sb.WriteString("data: [DONE]\n\n")
	case ProtoResponses:
		resp := BuildResponse(protocol, model, c, u)
		var final map[string]any
		_ = json.Unmarshal(resp, &final)
		id := str(final["id"])
		seq := 0
		ev := func(t string, extra map[string]any) {
			m := map[string]any{"type": t, "sequence_number": seq}
			for k, v := range extra {
				m[k] = v
			}
			seq++
			sb.WriteString(sse(t, m))
		}
		shell := map[string]any{"id": id, "object": "response", "created_at": now, "status": "in_progress", "model": model, "output": []any{}}
		ev("response.created", map[string]any{"response": shell})
		for i, x := range asList(final["output"]) {
			it := asMap(x)
			if str(it["type"]) == "message" {
				mid := str(it["id"])
				ev("response.output_item.added", map[string]any{"output_index": i, "item": map[string]any{"type": "message", "id": mid, "role": "assistant", "status": "in_progress", "content": []any{}}})
				ev("response.content_part.added", map[string]any{"item_id": mid, "output_index": i, "content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}}})
				ev("response.output_text.delta", map[string]any{"item_id": mid, "output_index": i, "content_index": 0, "delta": c.Text})
				ev("response.output_text.done", map[string]any{"item_id": mid, "output_index": i, "content_index": 0, "text": c.Text})
				ev("response.content_part.done", map[string]any{"item_id": mid, "output_index": i, "content_index": 0, "part": map[string]any{"type": "output_text", "text": c.Text, "annotations": []any{}}})
				ev("response.output_item.done", map[string]any{"output_index": i, "item": it})
				continue
			}
			fid := str(it["id"])
			ev("response.output_item.added", map[string]any{"output_index": i, "item": map[string]any{"type": "function_call", "id": fid, "call_id": it["call_id"], "name": it["name"], "arguments": "", "status": "in_progress"}})
			ev("response.function_call_arguments.delta", map[string]any{"item_id": fid, "output_index": i, "delta": it["arguments"]})
			ev("response.function_call_arguments.done", map[string]any{"item_id": fid, "output_index": i, "arguments": it["arguments"]})
			ev("response.output_item.done", map[string]any{"output_index": i, "item": it})
		}
		ev("response.completed", map[string]any{"response": final})
	case ProtoAnthropic:
		id := randID("msg_")
		sb.WriteString(sse("message_start", map[string]any{"type": "message_start", "message": map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": u.Input, "output_tokens": 0}}}))
		idx := 0
		if c.Text != "" || len(c.Calls) == 0 {
			sb.WriteString(sse("content_block_start", map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "text", "text": ""}}))
			sb.WriteString(sse("content_block_delta", map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "text_delta", "text": c.Text}}))
			sb.WriteString(sse("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx}))
			idx++
		}
		for _, call := range c.Calls {
			sb.WriteString(sse("content_block_start", map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": map[string]any{}}}))
			sb.WriteString(sse("content_block_delta", map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "input_json_delta", "partial_json": argString(call.Args)}}))
			sb.WriteString(sse("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx}))
			idx++
		}
		sb.WriteString(sse("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": finishFor(protocol, c), "stop_sequence": nil}, "usage": map[string]any{"output_tokens": u.Output}}))
		sb.WriteString(sse("message_stop", map[string]any{"type": "message_stop"}))
	case ProtoGemini:
		sb.WriteString(sse("", map[string]any{
			"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": geminiParts(c)}, "finishReason": finishFor(protocol, c), "index": 0}},
			"usageMetadata": map[string]any{"promptTokenCount": u.Input, "candidatesTokenCount": u.Output, "totalTokenCount": u.Input + u.Output},
			"modelVersion":  model,
		}))
	}
	return sb.String()
}

// ---- 流式增量 ---------------------------------------------------------------

// Delta 种类。
const (
	DeltaText     = "text"
	DeltaThinking = "thinking"
	DeltaToolCall = "tool_call"
)

type deltaRef struct {
	kind string
	text string
	set  func(string)
}

// locateDelta 在一个客户端协议的 SSE 事件里找出归一化增量的位置。
func locateDelta(protocol string, doc map[string]any) *deltaRef {
	switch protocol {
	case ProtoChat:
		choices := asList(doc["choices"])
		if len(choices) == 0 {
			return nil
		}
		d := asMap(asMap(choices[0])["delta"])
		if s := str(d["content"]); s != "" {
			return &deltaRef{DeltaText, s, func(t string) { d["content"] = t }}
		}
		for _, k := range []string{"reasoning_content", "reasoning"} {
			if s := str(d[k]); s != "" {
				k := k
				return &deltaRef{DeltaThinking, s, func(t string) { d[k] = t }}
			}
		}
		if tcs := asList(d["tool_calls"]); len(tcs) > 0 {
			return &deltaRef{DeltaToolCall, str(asMap(asMap(tcs[0])["function"])["arguments"]), func(string) {}}
		}
	case ProtoAnthropic:
		switch str(doc["type"]) {
		case "content_block_delta":
			d := asMap(doc["delta"])
			switch str(d["type"]) {
			case "text_delta":
				return &deltaRef{DeltaText, str(d["text"]), func(t string) { d["text"] = t }}
			case "thinking_delta":
				return &deltaRef{DeltaThinking, str(d["thinking"]), func(string) {}}
			case "input_json_delta":
				return &deltaRef{DeltaToolCall, str(d["partial_json"]), func(string) {}}
			}
		case "content_block_start":
			if b := asMap(doc["content_block"]); str(b["type"]) == "tool_use" {
				return &deltaRef{DeltaToolCall, str(b["name"]), func(string) {}}
			}
		}
	case ProtoResponses:
		switch str(doc["type"]) {
		case "response.output_text.delta":
			return &deltaRef{DeltaText, str(doc["delta"]), func(t string) { doc["delta"] = t }}
		case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
			return &deltaRef{DeltaThinking, str(doc["delta"]), func(string) {}}
		case "response.function_call_arguments.delta":
			return &deltaRef{DeltaToolCall, str(doc["delta"]), func(string) {}}
		}
	case ProtoGemini:
		cands := asList(doc["candidates"])
		if len(cands) == 0 {
			return nil
		}
		for _, x := range asList(asMap(asMap(cands[0])["content"])["parts"]) {
			p := asMap(x)
			if s, ok := p["text"].(string); ok && s != "" {
				kind := DeltaText
				if p["thought"] == true {
					kind = DeltaThinking
				}
				return &deltaRef{kind, s, func(t string) { p["text"] = t }}
			}
			if fc := asMap(firstOf(p, "functionCall", "function_call")); fc != nil {
				return &deltaRef{DeltaToolCall, str(fc["name"]), func(string) {}}
			}
		}
	}
	return nil
}

// ReadDelta 解析一个 SSE 事件的 data,返回其中的增量种类和文本。事件里没有增量时 ok 为 false。
func ReadDelta(protocol, data string) (kind, text string, ok bool) {
	doc, err := decodeObject([]byte(data))
	if err != nil {
		return "", "", false
	}
	if ref := locateDelta(protocol, doc); ref != nil {
		return ref.kind, ref.text, true
	}
	return "", "", false
}

// ReplaceDelta 把 SSE 事件 data 里的文本增量换成 text。非文本增量原样返回。
func ReplaceDelta(protocol, data, text string) string {
	doc, err := decodeObject([]byte(data))
	if err != nil {
		return data
	}
	ref := locateDelta(protocol, doc)
	if ref == nil || ref.kind != DeltaText {
		return data
	}
	ref.set(text)
	b, err := encodeJSON(doc)
	if err != nil {
		return data
	}
	return string(b)
}
