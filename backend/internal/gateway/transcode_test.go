package gateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChoosePlan(t *testing.T) {
	cases := []struct {
		client, model string
		upstream      string
		convert       bool
	}{
		{protoAnthropic, "claude-sonnet-5-5", protoAnthropic, false},
		{protoChat, "claude-sonnet-5-5", protoAnthropic, true},
		{protoResponses, "claude-sonnet-5-5", protoAnthropic, true},
		{protoGemini, "claude-sonnet-5-5", protoAnthropic, true},
		{protoChat, "gpt-5", protoChat, false},
		{protoResponses, "gpt-5", protoResponses, false},
		{protoAnthropic, "gpt-5", protoChat, true},
		{protoGemini, "gpt-5", protoChat, true},
		{protoGemini, "gemini-2.5-pro", protoGemini, false},
		{protoChat, "gemini-2.5-pro", protoChat, false},
		{protoAnthropic, "gemini-2.5-pro", protoChat, true},
		{protoResponses, "gemini-2.5-pro", protoChat, true},
	}
	for _, c := range cases {
		p, err := choosePlan(c.client, c.model, false)
		if err != nil || p.upstream != c.upstream || (p.tc != nil) != c.convert {
			t.Errorf("%s→%s: got %+v err=%v", c.client, c.model, p, err)
		}
	}
	if _, err := choosePlan("bogus", "gpt-5", false); err == nil {
		t.Error("unknown protocol should fail")
	}
}

func TestAnthropicToChatRoundTrip(t *testing.T) {
	tc := &anthropicToChat{model: "gpt-5"}
	up, err := tc.Request([]byte(`{"model":"gpt-5","max_tokens":100,"system":"be brief","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var chat struct {
		Messages []struct{ Role string } `json:"messages"`
	}
	_ = json.Unmarshal(up, &chat)
	if len(chat.Messages) != 2 || chat.Messages[0].Role != "system" {
		t.Fatalf("chat request: %s", up)
	}
	out, err := tc.Response([]byte(`{"id":"x","object":"chat.completion","model":"gpt-5","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		Type    string `json:"type"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
	}
	_ = json.Unmarshal(out, &a)
	if a.Type != "message" || len(a.Content) != 1 || a.Content[0].Text != "hello" || a.StopReason != "end_turn" {
		t.Fatalf("anthropic response: %s", out)
	}
}

func TestAnthropicFromChatStream(t *testing.T) {
	conv := (&anthropicToChat{model: "gpt-5"}).Stream()
	var out []string
	for _, d := range []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"}}]}`,
		`{"id":"c1","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
		`{"id":"c1","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`,
		`[DONE]`,
	} {
		out = append(out, conv.Feed(sseEvent{Data: d})...)
	}
	out = append(out, conv.Finish()...)
	all := strings.Join(out, "")
	for _, want := range []string{"event: message_start", "event: content_block_delta", `"text":"Hel"`, `"text":"lo"`, "event: message_delta", "event: message_stop"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
}

func TestChatToAnthropicChain(t *testing.T) {
	p, _ := choosePlan(protoChat, "claude-sonnet-5-5", false)
	up, err := p.tc.Request([]byte(`{"model":"claude-sonnet-5-5","messages":[{"role":"system","content":"s"},{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		Model    string `json:"model"`
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(up, &a); err != nil || a.Model != "claude-sonnet-5-5" || len(a.Messages) == 0 {
		t.Fatalf("anthropic request: %s (%v)", up, err)
	}
	out, err := p.tc.Response([]byte(`{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"yo"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	var chat struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &chat); err != nil || len(chat.Choices) != 1 || chat.Choices[0].Message.Content != "yo" {
		t.Fatalf("chat response: %s (%v)", out, err)
	}
}

func TestChatToAnthropicChainStream(t *testing.T) {
	p, _ := choosePlan(protoChat, "claude-sonnet-5-5", true)
	if _, err := p.tc.Request([]byte(`{"model":"claude-sonnet-5-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)); err != nil {
		t.Fatal(err)
	}
	conv := p.tc.Stream()
	var out []string
	for _, e := range []sseEvent{
		{Event: "message_start", Data: `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`},
		{Event: "content_block_start", Data: `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{Event: "content_block_delta", Data: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"yo"}}`},
		{Event: "content_block_stop", Data: `{"type":"content_block_stop","index":0}`},
		{Event: "message_delta", Data: `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`},
		{Event: "message_stop", Data: `{"type":"message_stop"}`},
	} {
		out = append(out, conv.Feed(e)...)
	}
	out = append(out, conv.Finish()...)
	all := strings.Join(out, "")
	if !strings.Contains(all, `"content":"yo"`) || !strings.Contains(all, "data: [DONE]") {
		t.Fatalf("chat stream:\n%s", all)
	}
}

func TestGeminiRequestToChat(t *testing.T) {
	tc := &geminiToChat{model: "gpt-5"}
	up, err := tc.Request([]byte(`{
		"systemInstruction":{"parts":[{"text":"be brief"}]},
		"contents":[
			{"role":"user","parts":[{"text":"weather?"}]},
			{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Paris"}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"get_weather","response":{"temp":20}}}]}],
		"tools":[{"functionDeclarations":[{"name":"get_weather","description":"d","parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}}}}]}],
		"generationConfig":{"temperature":0.2,"maxOutputTokens":64}}`))
	if err != nil {
		t.Fatal(err)
	}
	var chat struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID string `json:"id"`
			} `json:"tool_calls"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Parameters struct {
					Type string `json:"type"`
				} `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(up, &chat); err != nil {
		t.Fatal(err)
	}
	roles := []string{}
	for _, m := range chat.Messages {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool" {
		t.Fatalf("roles %v\n%s", roles, up)
	}
	if chat.Messages[3].ToolCallID == "" || chat.Messages[3].ToolCallID != chat.Messages[2].ToolCalls[0].ID {
		t.Fatalf("tool call id not matched: %s", up)
	}
	if chat.Tools[0].Function.Parameters.Type != "object" || chat.MaxTokens != 64 {
		t.Fatalf("tools/params: %s", up)
	}
}

func TestGeminiResponseFromChat(t *testing.T) {
	tc := &geminiToChat{model: "gpt-5"}
	out, err := tc.Response([]byte(`{"id":"c","choices":[{"index":0,"message":{"role":"assistant","content":"hi","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{\"a\":1}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`))
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text         string `json:"text"`
					FunctionCall *struct {
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata struct {
			Prompt int `json:"promptTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(out, &g); err != nil {
		t.Fatal(err)
	}
	parts := g.Candidates[0].Content.Parts
	if len(parts) != 2 || parts[0].Text != "hi" || parts[1].FunctionCall == nil || parts[1].FunctionCall.Args["a"] != float64(1) || g.UsageMetadata.Prompt != 5 {
		t.Fatalf("gemini response: %s", out)
	}
}

func TestGeminiStreamFromChat(t *testing.T) {
	conv := (&geminiToChat{model: "gpt-5", stream: true}).Stream()
	var out []string
	for _, d := range []string{
		`{"choices":[{"index":0,"delta":{"content":"He"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"llo"},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
		`[DONE]`,
	} {
		out = append(out, conv.Feed(sseEvent{Data: d})...)
	}
	out = append(out, conv.Finish()...)
	all := strings.Join(out, "")
	for _, want := range []string{`"text":"He"`, `"text":"llo"`, `"finishReason":"STOP"`, `"promptTokenCount":3`} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
}

func TestSSEReader(t *testing.T) {
	evs := parseSSEText("event: a\ndata: 1\n\n: comment\ndata: 2\ndata: 3\n\ndata: [DONE]\n\n")
	if len(evs) != 3 || evs[0].Event != "a" || evs[0].Data != "1" || evs[1].Data != "2\n3" || evs[2].Data != "[DONE]" {
		t.Fatalf("%+v", evs)
	}
}

func TestUpstreamMessage(t *testing.T) {
	if m := upstreamMessage([]byte(`{"error":{"message":"bad key"}}`)); m != "bad key" {
		t.Fatal(m)
	}
	if m := upstreamMessage([]byte("plain text")); m != "plain text" {
		t.Fatal(m)
	}
}
