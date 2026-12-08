package usage

import (
	"testing"
	"time"
)

func feed(stream bool, chunks ...string) Tokens {
	s := NewSniffer(stream)
	for _, c := range chunks {
		_, _ = s.Write([]byte(c))
	}
	return s.Finish()
}

func TestSnifferOpenAIStream(t *testing.T) {
	u := feed(true,
		"data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n",
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"comple", // 跨块
		"tion_tokens\":5}}\n\ndata: [DONE]\n\n")
	if u.Input != 10 || u.Output != 5 {
		t.Fatalf("got %+v", u)
	}
}

func TestSnifferAnthropicStream(t *testing.T) {
	u := feed(true,
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":25,\"output_tokens\":1}}}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":42}}\n\n")
	if u.Input != 25 || u.Output != 42 {
		t.Fatalf("got %+v", u)
	}
}

func TestSnifferResponsesStream(t *testing.T) {
	u := feed(true, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":7,\"output_tokens\":9}}}\n\n")
	if u.Input != 7 || u.Output != 9 {
		t.Fatalf("got %+v", u)
	}
}

func TestSnifferGeminiAndPlainJSON(t *testing.T) {
	if u := feed(false, `{"candidates":[],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}`); u.Input != 3 || u.Output != 4 {
		t.Fatalf("gemini got %+v", u)
	}
	if u := feed(false, "{\n \"usage\": {\"prompt_tokens\": 2000,\n \"completion_tokens\": 1000}}"); u.Input != 2000 || u.Output != 1000 {
		t.Fatalf("plain got %+v", u)
	}
	if u := feed(false, `{"error":"x"}`); u != (Tokens{}) {
		t.Fatalf("no usage got %+v", u)
	}
}

func TestSnifferCacheSemantics(t *testing.T) {
	// Anthropic:input_tokens 不含缓存,缓存读写是单独字段
	if a := feed(false, `{"usage":{"input_tokens":10,"cache_read_input_tokens":400,"cache_creation_input_tokens":50,"output_tokens":7}}`); a != (Tokens{Input: 10, Output: 7, CacheRead: 400, CacheWrite: 50}) {
		t.Fatalf("anthropic %+v", a)
	}
	// OpenAI Chat:prompt_tokens 含缓存命中
	if c := feed(false, `{"usage":{"prompt_tokens":500,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":400}}}`); c != (Tokens{Input: 100, Output: 20, CacheRead: 400}) {
		t.Fatalf("chat %+v", c)
	}
	// Responses
	if r := feed(true, "data: {\"response\":{\"usage\":{\"input_tokens\":300,\"output_tokens\":9,\"input_tokens_details\":{\"cached_tokens\":100}}}}\n\n"); r != (Tokens{Input: 200, Output: 9, CacheRead: 100}) {
		t.Fatalf("responses %+v", r)
	}
	// Gemini
	if g := feed(false, `{"usageMetadata":{"promptTokenCount":50,"cachedContentTokenCount":20,"candidatesTokenCount":5}}`); g != (Tokens{Input: 30, Output: 5, CacheRead: 20}) {
		t.Fatalf("gemini %+v", g)
	}
}

func TestFirstTokenDetection(t *testing.T) {
	cases := map[string]struct {
		lines []string
		want  bool
	}{
		"chat: role-only chunk is not a token": {[]string{`data: {"choices":[{"delta":{"role":"assistant","content":""}}]}`}, false},
		"chat: content":                        {[]string{`data: {"choices":[{"delta":{"content":"Hel"}}]}`}, true},
		"chat: role then content":              {[]string{`data: {"choices":[{"delta":{"role":"assistant","content":""}}]}`, `data: {"choices":[{"delta":{"content":"ok"}}]}`}, true},
		"anthropic: message_start only":        {[]string{`data: {"type":"message_start","message":{"content":[],"usage":{"input_tokens":3}}}`}, false},
		"anthropic: empty text block start":    {[]string{`data: {"type":"content_block_start","content_block":{"type":"text","text":""}}`}, false},
		"anthropic: text delta":                {[]string{`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`}, true},
		"responses: output_text delta":         {[]string{`data: {"type":"response.output_text.delta","delta":"ok"}`}, true},
		"gemini: text part":                    {[]string{`data: {"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`}, true},
		"done marker":                          {[]string{`data: [DONE]`}, false},
	}
	for name, c := range cases {
		s := NewSniffer(true)
		for _, l := range c.lines {
			_, _ = s.Write([]byte(l + "\n\n"))
		}
		if _, got := s.FirstTokenAt(); got != c.want {
			t.Errorf("%s: got %v want %v", name, got, c.want)
		}
	}
}

func TestFirstTokenIsFirstOccurrence(t *testing.T) {
	s := NewSniffer(true)
	_, _ = s.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"))
	first, _ := s.FirstTokenAt()
	time.Sleep(20 * time.Millisecond)
	_, _ = s.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"b\"}}]}\n\n"))
	if again, _ := s.FirstTokenAt(); !again.Equal(first) {
		t.Fatal("first token time must not move")
	}
	if _, ok := NewSniffer(false).FirstTokenAt(); ok {
		t.Fatal("non-stream has no first token")
	}
}

func TestTPS(t *testing.T) {
	first := time.Now()
	if v := TPS(101, first, first.Add(2*time.Second)); v == nil || *v < 49.9 || *v > 50.1 {
		t.Fatalf("expected 50 tps, got %v", v)
	}
	if TPS(5, first, first.Add(time.Second)) != nil {
		t.Error("too few tokens must give nil")
	}
	if TPS(100, first, first.Add(10*time.Millisecond)) != nil {
		t.Error("too short window must give nil")
	}
	if TPS(100, time.Time{}, first) != nil {
		t.Error("no first token must give nil")
	}
}

func TestSnifferResponseID(t *testing.T) {
	s := NewSniffer(false)
	_, _ = s.Write([]byte(`{"id":"resp_abc123","object":"response","usage":{"input_tokens":3,"output_tokens":4}}`))
	s.Finish()
	if s.ID() != "resp_abc123" {
		t.Fatalf("got %q", s.ID())
	}

	s = NewSniffer(true)
	_, _ = s.Write([]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream9\",\"status\":\"in_progress\"}}\n\n" +
		"data: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"msg_1\"}}\n\n"))
	s.Finish()
	if s.ID() != "resp_stream9" {
		t.Fatalf("stream keeps the first id, got %q", s.ID())
	}

	s = NewSniffer(false)
	_, _ = s.Write([]byte(`{"request_id":"vid-77","status":"pending"}`))
	s.Finish()
	if s.ID() != "vid-77" {
		t.Fatalf("got %q", s.ID())
	}

	s = NewSniffer(false)
	_, _ = s.Write([]byte(`{"data":[{"embedding":[0.1]}]}`))
	s.Finish()
	if s.ID() != "" {
		t.Fatalf("no id expected, got %q", s.ID())
	}
}
