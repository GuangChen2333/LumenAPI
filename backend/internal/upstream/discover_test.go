package upstream

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

// modelsServer 在给定的路径上提供模型列表,其余路径 404。key 不对返回 401。
func modelsServer(t *testing.T, paths map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for p, body := range paths {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer k" {
				http.Error(w, `{"error":{"message":"bad key"}}`, 401)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

const twoModels = `{"data":[{"id":"gpt-5"},{"id":"claude-haiku-5-5"}]}`

func TestRootNormalization(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.com":      "https://a.com",
		"https://a.com/":     "https://a.com",
		"https://a.com/v1":   "https://a.com",
		"https://a.com/v1/":  "https://a.com",
		" https://a.com/v1 ": "https://a.com",
		"https://a.com/api":  "https://a.com/api",
	} {
		if got := Root(in); got != want {
			t.Errorf("%q → %q want %q", in, got, want)
		}
	}
}

func TestDiscoverFindsPrefixWhateverTheUserTyped(t *testing.T) {
	withV1 := modelsServer(t, map[string]string{"/v1/models": twoModels})
	bare := modelsServer(t, map[string]string{"/models": twoModels})
	for _, typed := range []string{"", "/", "/v1", "/v1/"} {
		d := Discover(context.Background(), withV1.URL+typed, "k", "/v1")
		if !d.OK() || d.Prefix != "/v1" || d.Root != withV1.URL || len(d.Models) != 2 {
			t.Errorf("v1 server, typed %q: %+v", typed, d)
		}
		d = Discover(context.Background(), bare.URL+typed, "k", "/v1")
		if !d.OK() || d.Prefix != "" || d.Root != bare.URL {
			t.Errorf("bare server, typed %q: %+v", typed, d)
		}
	}
}

func TestDiscoverSkipsPathsThatAnswerWithHTML(t *testing.T) {
	// 网站首页对任何路径都返回 200 的 HTML,真正的接口在没有前缀的路径上
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(twoModels))
			return
		}
		_, _ = w.Write([]byte("<html>welcome</html>"))
	}))
	defer srv.Close()
	d := Discover(context.Background(), srv.URL, "ignored", "/v1")
	if !d.OK() || d.Prefix != "" {
		t.Fatalf("%+v", d)
	}
}

func TestDiscoverErrors(t *testing.T) {
	srv := modelsServer(t, map[string]string{"/v1/models": twoModels})
	if d := Discover(context.Background(), srv.URL, "wrong", "/v1"); d.OK() || !strings.Contains(d.Err, "密钥") {
		t.Fatalf("bad key should say so: %+v", d)
	}
	if d := Discover(context.Background(), srv.URL+"/nope", "k", "/v1"); d.OK() {
		t.Fatalf("wrong path must fail: %+v", d)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	if d := Discover(context.Background(), url, "k", "/v1"); d.OK() || !strings.Contains(d.Err, "无法连接") {
		t.Fatalf("unreachable: %+v", d)
	}
}

func TestPreferredPrefixIsTriedFirst(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		_, _ = w.Write([]byte(twoModels))
	}))
	defer srv.Close()
	Discover(context.Background(), srv.URL, "k", "")
	if len(hits) != 1 || hits[0] != "/models" {
		t.Fatalf("known-bare upstream should be asked at /models first: %v", hits)
	}
}

func TestEndpointFollowsPrefix(t *testing.T) {
	u := &store.Upstream{BaseURL: "https://a.com/v1/", APIPrefix: "/v1"}
	if got := Endpoint(u, "/v1/chat/completions"); got != "https://a.com/v1/chat/completions" {
		t.Fatal(got)
	}
	u.APIPrefix = ""
	if got := Endpoint(u, "/v1/chat/completions"); got != "https://a.com/chat/completions" {
		t.Fatal(got)
	}
	if got := Endpoint(u, "/v1beta/models/x"); got != "https://a.com/v1beta/models/x" {
		t.Fatalf("v1beta must not be rewritten: %s", got)
	}
}

func TestPickProbeModel(t *testing.T) {
	u := &store.Upstream{Models: []string{"gpt-5", "claude-opus-5-5", "claude-haiku-5-5", "gpt-5-mini"}}
	if got := PickProbeModel(u); got != "claude-haiku-5-5" {
		t.Fatalf("cheapest hint first: %s", got)
	}
	u.DisabledModels = []string{"claude-haiku-5-5"}
	if got := PickProbeModel(u); got != "gpt-5-mini" {
		t.Fatalf("disabled models are skipped: %s", got)
	}
	u.ProbeModel = "gpt-5"
	if got := PickProbeModel(u); got != "gpt-5" {
		t.Fatalf("explicit choice wins: %s", got)
	}
	if got := PickProbeModel(&store.Upstream{Models: []string{"o-big", "text-embedding-mini"}}); got != "o-big" {
		t.Fatalf("embedding models must not be probed with chat: %s", got)
	}
	if got := PickProbeModel(&store.Upstream{}); got != "" {
		t.Fatal("no models → no probe model")
	}
}

// chatServer 模拟一个流式对话接口:先发角色块(无文本),过 delay 再发 words 个文本块和用量。
func chatServer(t *testing.T, words int, delay time.Duration, check func(r *http.Request, body string) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		_, _ = fmt.Fprint(buf, "")
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		body := string(b[:n])
		if check != nil {
			if status, msg := check(r, body); status != 0 {
				http.Error(w, msg, status)
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n")
		f.Flush()
		time.Sleep(delay)
		for i := 0; i < words; i++ {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok \"}}]}\n\n")
			f.Flush()
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":%d}}\n\ndata: [DONE]\n\n", words)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestChatProbeMeasuresFirstTokenAndSpeed(t *testing.T) {
	srv := chatServer(t, 20, 150*time.Millisecond, nil)
	u := &store.Upstream{BaseURL: srv.URL, APIPrefix: "", APIKey: "k"}
	r := ChatProbe(context.Background(), u, "gpt-5-mini")
	if !r.OK || r.TTFTMS == nil || r.TPS == nil {
		t.Fatalf("%+v", r)
	}
	// 角色块不算首字:首字应在 ~150ms 之后,而不是立刻
	if *r.TTFTMS < 140 || *r.TTFTMS > 1000 {
		t.Errorf("ttft should reflect the first text token, got %dms", *r.TTFTMS)
	}
	if *r.TPS <= 0 || r.LatencyMS < *r.TTFTMS {
		t.Errorf("tps=%v latency=%d ttft=%d", *r.TPS, r.LatencyMS, *r.TTFTMS)
	}
}

func TestChatProbeShortReplyHasNoTPS(t *testing.T) {
	srv := chatServer(t, 2, 0, nil)
	r := ChatProbe(context.Background(), &store.Upstream{BaseURL: srv.URL, APIKey: "k"}, "gpt-5-mini")
	if !r.OK || r.TTFTMS == nil || r.TPS != nil {
		t.Fatalf("a 2-token reply is too short for a meaningful TPS: %+v", r)
	}
}

func TestChatProbeRequestShape(t *testing.T) {
	var gotPath, gotBody, gotAuth string
	srv := chatServer(t, 3, 0, func(r *http.Request, body string) (int, string) {
		gotPath, gotBody, gotAuth = r.URL.Path, body, r.Header.Get("Authorization")
		return 0, ""
	})
	u := &store.Upstream{BaseURL: srv.URL, APIPrefix: "/v1", APIKey: "secret"}
	ChatProbe(context.Background(), u, "gpt-5-mini")
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer secret" || !strings.Contains(gotBody, `Reply with only \"ok\".`) || !strings.Contains(gotBody, `"stream":true`) || !strings.Contains(gotBody, `"max_tokens":16`) {
		t.Fatalf("%s %s\n%s", gotPath, gotAuth, gotBody)
	}
	// claude 模型走 Messages 接口并带版本头
	var anthropicPath, version string
	srv2 := chatServer(t, 3, 0, func(r *http.Request, body string) (int, string) {
		anthropicPath, version = r.URL.Path, r.Header.Get("anthropic-version")
		return 0, ""
	})
	ChatProbe(context.Background(), &store.Upstream{BaseURL: srv2.URL, APIPrefix: "/v1", APIKey: "k"}, "claude-haiku-5-5")
	if anthropicPath != "/v1/messages" || version == "" {
		t.Fatalf("%s %q", anthropicPath, version)
	}
}

func TestChatProbeRetriesWithMaxCompletionTokens(t *testing.T) {
	calls := 0
	srv := chatServer(t, 4, 0, func(r *http.Request, body string) (int, string) {
		calls++
		if strings.Contains(body, `"max_tokens"`) {
			return 400, `{"error":{"message":"Unsupported parameter: 'max_tokens'. Use 'max_completion_tokens' instead."}}`
		}
		return 0, ""
	})
	r := ChatProbe(context.Background(), &store.Upstream{BaseURL: srv.URL, APIKey: "k"}, "gpt-5")
	if !r.OK || calls != 2 {
		t.Fatalf("reasoning models need max_completion_tokens: ok=%v calls=%d err=%s", r.OK, calls, r.Err)
	}
}

func TestChatProbeFailures(t *testing.T) {
	down := chatServer(t, 3, 0, func(r *http.Request, body string) (int, string) { return 502, "bad gateway" })
	if r := ChatProbe(context.Background(), &store.Upstream{BaseURL: down.URL, APIKey: "k"}, "gpt-5-mini"); r.OK || !strings.Contains(r.Err, "502") {
		t.Fatalf("%+v", r)
	}
	badKey := chatServer(t, 3, 0, func(r *http.Request, body string) (int, string) { return 401, `{"error":{"message":"invalid key"}}` })
	if r := ChatProbe(context.Background(), &store.Upstream{BaseURL: badKey.URL, APIKey: "k"}, "gpt-5-mini"); r.OK || !strings.Contains(r.Err, "invalid key") {
		t.Fatalf("upstream's own message should surface: %+v", r)
	}
	// 200 但没有任何内容也算失败
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer empty.Close()
	if r := ChatProbe(context.Background(), &store.Upstream{BaseURL: empty.URL, APIKey: "k"}, "gpt-5-mini"); r.OK {
		t.Fatalf("empty reply must not count as healthy: %+v", r)
	}
}
