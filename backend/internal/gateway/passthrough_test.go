package gateway

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

func form(t *testing.T, fields map[string]string, file string) (body []byte, contentType string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if file != "" {
		part, _ := w.CreateFormFile("image", "a.png")
		_, _ = part.Write([]byte(file))
	}
	_ = w.Close()
	return buf.Bytes(), w.FormDataContentType()
}

func TestModelOfJSONAndForm(t *testing.T) {
	if m := modelOf("application/json", []byte(`{"model":"text-embedding-3-small","input":"x"}`)); m != "text-embedding-3-small" {
		t.Fatal(m)
	}
	if m := modelOf("application/json", nil); m != "" {
		t.Fatal(m)
	}
	body, ct := form(t, map[string]string{"prompt": "cat", "model": "gpt-image-1"}, "PNGDATA")
	if m := modelOf(ct, body); m != "gpt-image-1" {
		t.Fatalf("form model: %q", m)
	}
	body, ct = form(t, map[string]string{"prompt": "cat"}, "PNGDATA")
	if m := modelOf(ct, body); m != "" {
		t.Fatalf("form without model: %q", m)
	}
}

func TestWithModelRewritesJSONKeepingOtherFieldsIntact(t *testing.T) {
	req := request{protocol: protoChat, model: "alias"}
	out, path := withModel(req, []byte(`{"model":"alias","big":12345678901234567890,"messages":[{"role":"user","content":"hi"}]}`), "real")
	if path != "" {
		t.Fatal(path)
	}
	if !strings.Contains(string(out), `"big":12345678901234567890`) {
		t.Fatalf("large numbers must survive: %s", out)
	}
	var doc struct{ Model string }
	_ = json.Unmarshal(out, &doc)
	if doc.Model != "real" {
		t.Fatalf("%s", out)
	}
	if out, _ := withModel(req, []byte("not json"), "real"); string(out) != "not json" {
		t.Fatalf("unparseable bodies are left for the upstream to reject: %s", out)
	}
}

func TestWithModelRewritesFormField(t *testing.T) {
	body, ct := form(t, map[string]string{"prompt": "cat", "model": "alias"}, "PNGDATA")
	out, _ := withModel(request{protocol: "images", model: "alias", contentType: ct}, body, "real")
	if m := modelOf(ct, out); m != "real" {
		t.Fatalf("model: %q", m)
	}
	if !bytes.Contains(out, []byte("PNGDATA")) || !bytes.Contains(out, []byte("cat")) {
		t.Fatal("other parts must be copied")
	}
}

func TestWithModelGeminiPathAndConvertedBody(t *testing.T) {
	req := request{protocol: protoGemini, model: "alias", path: "/v1beta/models/alias:generateContent"}
	body, path := withModel(req, []byte(`{"contents":[]}`), "real")
	if path != "/v1beta/models/real:generateContent" || string(body) != `{"contents":[]}` {
		t.Fatalf("native gemini upstream: %q %s", path, body)
	}
	body, path = withModel(req, []byte(`{"model":"alias","messages":[]}`), "real")
	if path != "/v1beta/models/real:generateContent" || !strings.Contains(string(body), `"model":"real"`) {
		t.Fatalf("converted body carries the model: %q %s", path, body)
	}
}

func TestAffinityExpiresAndIgnoresEmptyKeys(t *testing.T) {
	a := newAffinity()
	a.Put("", 1)
	if _, ok := a.Get(""); ok {
		t.Fatal("empty key must not be stored")
	}
	a.Put("k", 7)
	if id, ok := a.Get("k"); !ok || id != 7 {
		t.Fatal(id, ok)
	}
	a.mu.Lock()
	a.m["k"] = affinityEntry{upstream: 7, expires: time.Now().Add(-time.Second)}
	a.mu.Unlock()
	if _, ok := a.Get("k"); ok {
		t.Fatal("expired entries are dropped")
	}
}

func TestAffinityStaysBounded(t *testing.T) {
	a := newAffinity()
	for i := 0; i < affinityMax+500; i++ {
		a.Put(string(rune('a'+i%26))+strings.Repeat("x", i%7)+time.Duration(i).String(), int64(i))
	}
	if len(a.m) > affinityMax {
		t.Fatalf("size %d", len(a.m))
	}
}

func TestAffinityKeys(t *testing.T) {
	chat := func(sys, user string) []byte {
		b, _ := json.Marshal(map[string]any{"model": "m", "messages": []any{
			map[string]any{"role": "system", "content": sys}, map[string]any{"role": "user", "content": user},
		}})
		return b
	}
	h := http.Header{}
	_, s1 := affinityKeys(protoChat, 1, "m", h, chat("S", "first"))
	_, s2 := affinityKeys(protoChat, 1, "m", h, chat("S", "first"))
	if s1 == "" || s1 != s2 {
		t.Fatalf("same conversation head, same key: %q %q", s1, s2)
	}
	later, _ := json.Marshal(map[string]any{"model": "m", "messages": []any{
		map[string]any{"role": "system", "content": "S"}, map[string]any{"role": "user", "content": "first"},
		map[string]any{"role": "assistant", "content": "a"}, map[string]any{"role": "user", "content": "second"},
	}})
	if _, s := affinityKeys(protoChat, 1, "m", h, later); s != s1 {
		t.Fatal("later turns of the same conversation keep the key")
	}
	for name, other := range map[string]string{
		"other prompt": mustKey(chat("S", "different")), "other system": mustKey(chat("T", "first")),
	} {
		if other == s1 {
			t.Errorf("%s must differ", name)
		}
	}
	if _, s := affinityKeys(protoChat, 2, "m", h, chat("S", "first")); s == s1 {
		t.Error("different API keys never share a session")
	}
	if _, s := affinityKeys(protoChat, 1, "other-model", h, chat("S", "first")); s == s1 {
		t.Error("different models never share a session")
	}
	if _, s := affinityKeys(protoChat, 1, "m", h, []byte(`{"model":"m"}`)); s != "" {
		t.Errorf("nothing to fingerprint: %q", s)
	}
}

func mustKey(body []byte) string {
	_, s := affinityKeys(protoChat, 1, "m", http.Header{}, body)
	return s
}

func TestAffinityKeysPerProtocolAndHeaders(t *testing.T) {
	h := http.Header{}
	for protocol, body := range map[string]string{
		protoAnthropic: `{"model":"m","system":[{"type":"text","text":"S"}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`,
		protoResponses: `{"model":"m","instructions":"S","input":[{"role":"user","content":"hi"}]}`,
		protoGemini:    `{"systemInstruction":{"parts":[{"text":"S"}]},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
	} {
		if _, s := affinityKeys(protocol, 1, "m", h, []byte(body)); s == "" {
			t.Errorf("%s: expected a session key", protocol)
		}
	}
	obj, _ := affinityKeys(protoResponses, 1, "m", h, []byte(`{"model":"m","previous_response_id":"resp_1","input":"x"}`))
	if obj != "id:resp_1" {
		t.Fatalf("previous_response_id binds to the object: %q", obj)
	}
	h.Set("X-Session-Id", "abc")
	_, a := affinityKeys(protoChat, 1, "m", h, []byte(`{"model":"m"}`))
	_, b := affinityKeys(protoChat, 1, "m", h, []byte(`{"model":"m","messages":[{"role":"user","content":"zzz"}]}`))
	if a == "" || a != b {
		t.Fatalf("an explicit session header wins over content: %q %q", a, b)
	}
}

func TestMoveFirst(t *testing.T) {
	list := []*store.Upstream{{ID: 1}, {ID: 2}, {ID: 3}}
	got := moveFirst(list, 3)
	if got[0].ID != 3 || got[1].ID != 1 || got[2].ID != 2 || len(got) != 3 {
		t.Fatal(got)
	}
	if got := moveFirst(list, 9); len(got) != 3 || got[0].ID != 1 {
		t.Fatal("missing id leaves the order alone")
	}
}

func TestEstimateTokens(t *testing.T) {
	small := estimateTokens([]byte(`{"model":"claude","max_tokens":10,"messages":[{"role":"user","content":"hello world"}]}`))
	if small < 2 || small > 8 {
		t.Fatalf("short english text: %d", small)
	}
	big := estimateTokens([]byte(`{"model":"claude","messages":[{"role":"user","content":"` + strings.Repeat("hello world ", 400) + `"}]}`))
	if big < 1000 || big > 1500 {
		t.Fatalf("4800 chars is about 1200 tokens: %d", big)
	}
	cjk := estimateTokens([]byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("你好世界", 100) + `"}]}`))
	if cjk < 250 || cjk > 400 {
		t.Fatalf("400 CJK chars: %d", cjk)
	}
	img := estimateTokens([]byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`))
	if img != imageTokens {
		t.Fatalf("image: %d", img)
	}
	tools := estimateTokens([]byte(`{"tools":[{"name":"get_weather","description":"Get weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}]}`))
	if tools < 7 { // 名称 3 + 描述 3 + 参数名 1
		t.Fatalf("tool names, descriptions and parameter names count: %d", tools)
	}
	if estimateTokens([]byte(`{}`)) != 1 || estimateTokens(nil) < 1 {
		t.Fatal("never returns zero")
	}
}

func TestGeminiEmbeddingConversion(t *testing.T) {
	single := &geminiEmbedding{model: "text-embedding-3-small"}
	out, err := single.Request([]byte(`{"content":{"parts":[{"text":"hello"},{"text":"world"}]},"outputDimensionality":256}`))
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	_ = json.Unmarshal(out, &req)
	if req["model"] != "text-embedding-3-small" || req["input"] != "hello\nworld" || req["dimensions"] != float64(256) {
		t.Fatalf("%s", out)
	}
	resp, err := single.Response([]byte(`{"data":[{"embedding":[0.5,0.25]}],"usage":{"prompt_tokens":2}}`))
	if err != nil || string(resp) != `{"embedding":{"values":[0.5,0.25]}}` {
		t.Fatalf("%s %v", resp, err)
	}

	batch := &geminiEmbedding{model: "e", batch: true}
	out, err = batch.Request([]byte(`{"requests":[{"content":{"parts":[{"text":"a"}]}},{"content":{"parts":[{"text":"b"}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req = nil
	_ = json.Unmarshal(out, &req)
	if in, _ := req["input"].([]any); len(in) != 2 || in[1] != "b" {
		t.Fatalf("%s", out)
	}
	resp, err = batch.Response([]byte(`{"data":[{"embedding":[1]},{"embedding":[2]}]}`))
	if err != nil || string(resp) != `{"embeddings":[{"values":[1]},{"values":[2]}]}` {
		t.Fatalf("%s %v", resp, err)
	}
	if _, err := single.Request([]byte(`{}`)); err == nil {
		t.Fatal("empty content is rejected")
	}
	if _, err := batch.Request([]byte(`{"requests":[]}`)); err == nil {
		t.Fatal("empty batch is rejected")
	}
	if _, err := single.Response([]byte(`{"error":"x"}`)); err == nil {
		t.Fatal("unparseable upstream response is an error")
	}
}
