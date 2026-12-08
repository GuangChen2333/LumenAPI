package plugin

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func parse(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("不是合法 JSON: %v\n%s", err, b)
	}
	return m
}

func apply(t *testing.T, protocol, body string, ops Ops) map[string]any {
	t.Helper()
	out, err := ApplyOps(protocol, []byte(body), ops)
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, out)
}

func ptr(s string) *string { return &s }

const (
	chatBody      = `{"model":"gpt-5","temperature":0.2,"messages":[{"role":"system","content":"S"},{"role":"user","content":"hi"},{"role":"assistant","content":"yo"},{"role":"user","content":"q"}]}`
	anthropicBody = `{"model":"claude-x","max_tokens":10,"system":[{"type":"text","text":"S","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{"text":"keep"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"r"}]}]}`
	responsesBody = `{"model":"gpt-5","instructions":"S","input":"hello"}`
	geminiBody    = `{"systemInstruction":{"parts":[{"text":"S"}]},"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"text":"yo"}]},{"role":"user","parts":[{"text":"q"}]}],"generationConfig":{"temperature":0.3}}`
)

func TestSystemOpsPerProtocol(t *testing.T) {
	op := Ops{System: &SystemOp{Prepend: "A", Append: "Z"}}

	chat := apply(t, ProtoChat, chatBody, op)
	if got := chat["messages"].([]any)[0].(map[string]any)["content"]; got != "A\n\nS\n\nZ" {
		t.Errorf("chat: %v", got)
	}
	if chat["temperature"] != 0.2 {
		t.Error("chat: 其余字段必须保持不变")
	}

	ant := apply(t, ProtoAnthropic, anthropicBody, op)
	blocks := ant["system"].([]any)
	if len(blocks) != 3 || blocks[0].(map[string]any)["text"] != "A" || blocks[2].(map[string]any)["text"] != "Z" {
		t.Errorf("anthropic: %v", blocks)
	}
	if blocks[1].(map[string]any)["cache_control"] == nil {
		t.Error("anthropic: 原有的 cache_control 必须保留")
	}

	resp := apply(t, ProtoResponses, responsesBody, op)
	if resp["instructions"] != "A\n\nS\n\nZ" {
		t.Errorf("responses: %v", resp["instructions"])
	}

	gem := apply(t, ProtoGemini, geminiBody, op)
	parts := gem["systemInstruction"].(map[string]any)["parts"].([]any)
	if len(parts) != 3 || parts[0].(map[string]any)["text"] != "A" || parts[2].(map[string]any)["text"] != "Z" {
		t.Errorf("gemini: %v", parts)
	}
}

func TestSystemReplaceAndCreate(t *testing.T) {
	chat := apply(t, ProtoChat, chatBody, Ops{System: &SystemOp{Replace: ptr("NEW")}})
	msgs := chat["messages"].([]any)
	if len(msgs) != 4 || msgs[0].(map[string]any)["content"] != "NEW" {
		t.Errorf("replace: %v", msgs)
	}
	// 没有系统提示时新建
	for _, p := range []struct{ proto, body string }{
		{ProtoChat, `{"model":"m","messages":[{"role":"user","content":"x"}]}`},
		{ProtoAnthropic, `{"model":"m","max_tokens":1,"messages":[{"role":"user","content":"x"}]}`},
		{ProtoResponses, `{"model":"m","input":"x"}`},
		{ProtoGemini, `{"contents":[{"role":"user","parts":[{"text":"x"}]}]}`},
	} {
		doc := apply(t, p.proto, p.body, Ops{System: &SystemOp{Append: "SYS"}})
		v, err := ReadView(p.proto, mustMarshal(doc))
		if err != nil || v.System != "SYS" {
			t.Errorf("%s: system=%q err=%v", p.proto, v.System, err)
		}
	}
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestMessageOps(t *testing.T) {
	op := Ops{Messages: &MessagesOp{
		Prepend:        []Msg{{Role: "user", Text: "P"}},
		BeforeLastUser: []Msg{{Role: "user", Text: "ex-q"}, {Role: "assistant", Text: "ex-a"}},
		Append:         []Msg{{Role: "assistant", Text: "END"}},
	}}
	v := func(proto, body string) []Msg {
		out, err := ApplyOps(proto, []byte(body), op)
		if err != nil {
			t.Fatal(err)
		}
		view, err := ReadView(proto, out)
		if err != nil {
			t.Fatal(err)
		}
		return view.Messages
	}
	want := []string{"P", "hi", "yo", "ex-q", "ex-a", "q", "END"}
	for proto, body := range map[string]string{ProtoChat: chatBody, ProtoGemini: geminiBody} {
		var got []string
		for _, m := range v(proto, body) {
			got = append(got, m.Text)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v", proto, got)
		}
	}
	// Responses 的字符串 input 会被转成消息数组
	var texts []string
	for _, m := range v(ProtoResponses, responsesBody) {
		texts = append(texts, m.Text)
	}
	if want := []string{"P", "ex-q", "ex-a", "hello", "END"}; !reflect.DeepEqual(texts, want) {
		t.Errorf("responses: %v", texts)
	}
}

func TestBeforeLastUserSkipsToolResults(t *testing.T) {
	// 最后一条用户消息只有 tool_result,在它前面插入会拆开 tool_use 与 tool_result,必须选更早的用户消息
	doc := apply(t, ProtoAnthropic, anthropicBody, Ops{Messages: &MessagesOp{BeforeLastUser: []Msg{{Role: "user", Text: "X"}}}})
	msgs := doc["messages"].([]any)
	if len(msgs) != 4 || msgs[0].(map[string]any)["content"] != "X" {
		t.Fatalf("%v", msgs)
	}
	last := msgs[3].(map[string]any)["content"].([]any)[0].(map[string]any)
	if last["type"] != "tool_result" || msgs[2].(map[string]any)["role"] != "assistant" {
		t.Error("tool_use / tool_result 配对被破坏")
	}
}

func TestLastUserPrefixSuffix(t *testing.T) {
	op := Ops{Messages: &MessagesOp{LastUser: &struct {
		Prefix string `json:"prefix"`
		Suffix string `json:"suffix"`
	}{Prefix: "PRE", Suffix: "SUF"}}}
	chat := apply(t, ProtoChat, chatBody, op)
	if got := chat["messages"].([]any)[3].(map[string]any)["content"]; got != "PRE\n\nq\n\nSUF" {
		t.Errorf("chat: %v", got)
	}
	gem := apply(t, ProtoGemini, geminiBody, op)
	parts := gem["contents"].([]any)[2].(map[string]any)["parts"].([]any)
	if len(parts) != 3 || parts[0].(map[string]any)["text"] != "PRE" || parts[2].(map[string]any)["text"] != "SUF" {
		t.Errorf("gemini: %v", parts)
	}
	// Anthropic 最后一条带文本的用户消息是第一条,tool_result 那条不动
	ant := apply(t, ProtoAnthropic, anthropicBody, op)
	if got := ant["messages"].([]any)[0].(map[string]any)["content"]; got != "PRE\n\nhi\n\nSUF" {
		t.Errorf("anthropic: %v", got)
	}
}

func TestRedact(t *testing.T) {
	body := `{"model":"claude-x","max_tokens":1,"system":"key sk-123","messages":[{"role":"user","content":[{"type":"text","text":"call 13800001111 now"}]},{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"f","input":{"text":"13800001111"}}]}]}`
	doc := apply(t, ProtoAnthropic, body, Ops{Redact: []RedactRule{{Pattern: `1\d{10}`, Replace: "[phone]"}, {Pattern: `sk-\w+`, Replace: "[key]"}}})
	if doc["system"] != "key [key]" {
		t.Errorf("system: %v", doc["system"])
	}
	msgs := doc["messages"].([]any)
	if got := msgs[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]; got != "call [phone] now" {
		t.Errorf("text: %v", got)
	}
	if got := msgs[1].(map[string]any)["content"].([]any)[0].(map[string]any)["input"].(map[string]any)["text"]; got != "13800001111" {
		t.Errorf("工具参数不应被脱敏: %v", got)
	}
	if _, err := ApplyOps(ProtoChat, []byte(chatBody), Ops{Redact: []RedactRule{{Pattern: `(`}}}); err == nil {
		t.Error("无效正则必须报错")
	}
}

func TestParams(t *testing.T) {
	chat := apply(t, ProtoChat, chatBody, Ops{Params: &ParamsOp{Set: map[string]any{"max_tokens": 99, "model": "evil"}, Delete: []string{"temperature"}}})
	if chat["max_tokens"] != float64(99) || chat["temperature"] != nil || chat["model"] != "gpt-5" {
		t.Errorf("%v", chat)
	}
	gem := apply(t, ProtoGemini, geminiBody, Ops{Params: &ParamsOp{Set: map[string]any{"maxOutputTokens": 50}}})
	gc := gem["generationConfig"].(map[string]any)
	if gc["maxOutputTokens"] != float64(50) || gc["temperature"] != 0.3 {
		t.Errorf("%v", gc)
	}
}

func TestToolsAddRemove(t *testing.T) {
	add := ToolDef{Name: "lookup", Description: "d", Parameters: map[string]any{"type": "object"}}
	for _, p := range []struct{ proto, body string }{
		{ProtoChat, chatBody}, {ProtoAnthropic, anthropicBody}, {ProtoResponses, responsesBody}, {ProtoGemini, geminiBody},
	} {
		out, err := ApplyOps(p.proto, []byte(p.body), Ops{Tools: &ToolsOp{Add: []ToolDef{add, add}}})
		if err != nil {
			t.Fatal(err)
		}
		v, _ := ReadView(p.proto, out)
		if len(v.Tools) != 1 || v.Tools[0] != "lookup" {
			t.Errorf("%s: add: %v", p.proto, v.Tools)
		}
		out, _ = ApplyOps(p.proto, out, Ops{Tools: &ToolsOp{Remove: []string{"lookup"}}})
		v, _ = ReadView(p.proto, out)
		if len(v.Tools) != 0 || strings.Contains(string(out), `"tools"`) {
			t.Errorf("%s: remove: %v %s", p.proto, v.Tools, out)
		}
	}
}

func TestInjectedSizeLimit(t *testing.T) {
	big := strings.Repeat("x", maxInjected+1)
	if _, err := ApplyOps(ProtoChat, []byte(chatBody), Ops{System: &SystemOp{Append: big}}); err == nil {
		t.Error("超长注入必须被拒绝")
	}
}

func TestReadViewAndParseOps(t *testing.T) {
	v, err := ReadView(ProtoChat, []byte(chatBody))
	if err != nil || v.System != "S" || len(v.Messages) != 3 || v.Params["temperature"] == nil {
		t.Fatalf("%+v %v", v, err)
	}
	ops, err := ParseOps(map[string]any{"system": map[string]any{"append": "x"}, "messages": map[string]any{"lastUser": map[string]any{"suffix": "y"}}})
	if err != nil || ops.System.Append != "x" || ops.Messages.LastUser.Suffix != "y" {
		t.Fatalf("%+v %v", ops, err)
	}
	if _, err := ParseOps(map[string]any{"system": "oops"}); err == nil {
		t.Error("格式不对必须报错")
	}
}

func TestCompletionRoundTrip(t *testing.T) {
	c := Completion{Text: "hello", Calls: []Call{{ID: "call_1", Name: "lookup", Args: map[string]any{"q": "x"}}}}
	for _, proto := range []string{ProtoChat, ProtoResponses, ProtoAnthropic, ProtoGemini} {
		body := BuildResponse(proto, "m", c, Tokens{Input: 3, Output: 4})
		parse(t, body)
		got, err := ReadCompletion(proto, body)
		if err != nil {
			t.Fatal(proto, err)
		}
		if got.Text != "hello" || len(got.Calls) != 1 || got.Calls[0].Name != "lookup" || got.Calls[0].Args.(map[string]any)["q"] != "x" {
			t.Errorf("%s: %+v", proto, got)
		}
		out, err := ReplaceText(proto, body, "bye")
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := ReadCompletion(proto, out); got.Text != "bye" || len(got.Calls) != 1 {
			t.Errorf("%s: replace: %+v", proto, got)
		}
	}
}

func TestBuildStreamIsSSE(t *testing.T) {
	c := Completion{Text: "hello", Calls: []Call{{ID: "c1", Name: "f", Args: map[string]any{}}}}
	for _, proto := range []string{ProtoChat, ProtoResponses, ProtoAnthropic, ProtoGemini} {
		s := BuildStream(proto, "m", c, Tokens{})
		var text string
		for _, block := range strings.Split(strings.TrimSpace(s), "\n\n") {
			var data string
			for _, line := range strings.Split(block, "\n") {
				if strings.HasPrefix(line, "data: ") {
					data = strings.TrimPrefix(line, "data: ")
				}
			}
			if data == "" || data == "[DONE]" {
				continue
			}
			parse(t, []byte(data))
			if k, tx, ok := ReadDelta(proto, data); ok && k == DeltaText {
				text += tx
			}
		}
		if text != "hello" {
			t.Errorf("%s: 流里的文本 %q", proto, text)
		}
	}
}

func TestDeltaReplace(t *testing.T) {
	cases := map[string]string{
		ProtoChat:      `{"choices":[{"index":0,"delta":{"content":"abc"}}]}`,
		ProtoAnthropic: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"abc"}}`,
		ProtoResponses: `{"type":"response.output_text.delta","delta":"abc"}`,
		ProtoGemini:    `{"candidates":[{"content":{"parts":[{"text":"abc"}]}}]}`,
	}
	for proto, data := range cases {
		out := ReplaceDelta(proto, data, "XYZ")
		if k, text, ok := ReadDelta(proto, out); !ok || k != DeltaText || text != "XYZ" {
			t.Errorf("%s: %s", proto, out)
		}
	}
	think := `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`
	if k, _, _ := ReadDelta(ProtoAnthropic, think); k != DeltaThinking || ReplaceDelta(ProtoAnthropic, think, "x") != think {
		t.Error("思考增量只读")
	}
}

func TestAppendToolRound(t *testing.T) {
	c := Completion{Text: "let me check", Calls: []Call{
		{ID: "call_0", Name: "client_tool", Args: map[string]any{}},
		{ID: "call_1", Name: "lookup", Args: map[string]any{"q": "x"}},
	}}
	for proto, req := range map[string]string{ProtoChat: chatBody, ProtoAnthropic: anthropicBody, ProtoResponses: responsesBody, ProtoGemini: geminiBody} {
		resp := BuildResponse(proto, "m", c, Tokens{})
		id := "call_1"
		if proto == ProtoGemini {
			id = "call_2" // Gemini 没有调用 ID,用 part 的序号,文本占 0 号位
		}
		res := []ToolResult{{Call: Call{ID: id, Name: "lookup"}, Content: `{"ok":true}`}}
		out, err := AppendToolRound(proto, []byte(req), resp, res)
		if err != nil {
			t.Fatal(proto, err)
		}
		s := string(out)
		parse(t, out)
		if strings.Contains(s, "client_tool") {
			t.Errorf("%s: 客户端工具的调用必须被丢弃", proto)
		}
		if !strings.Contains(s, "lookup") || !strings.Contains(s, "ok") {
			t.Errorf("%s: 缺少注入工具的调用或结果: %s", proto, s)
		}
	}
}

func TestDisableStream(t *testing.T) {
	out, err := DisableStream(ProtoChat, []byte(`{"model":"m","stream":true,"stream_options":{"include_usage":true},"messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	doc := parse(t, out)
	if doc["stream"] != false || doc["stream_options"] != nil {
		t.Errorf("%v", doc)
	}
}
