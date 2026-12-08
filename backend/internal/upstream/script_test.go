package upstream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

func usageServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, `{"error":"bad key"}`, 401)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func run(t *testing.T, src, base string) (ScriptRun, error) {
	t.Helper()
	return RunBalanceScript(context.Background(), src, base, "secret")
}

const goodScript = `
interface Ctx { baseUrl: string; apiKey: string }
export default async function ({ baseUrl, apiKey }: Ctx): Promise<{ remaining: number }> {
  const res = await fetch(baseUrl + "/usage", { headers: { Authorization: "Bearer " + apiKey } })
  if (!res.ok) throw new Error("HTTP " + res.status)
  const data = await res.json()
  console.log("raw", data)
  return { remaining: Number(data.balance) / 100 }
}`

func TestScriptTypeScriptAsyncFetch(t *testing.T) {
	srv := usageServer(t, `{"balance": 1250}`)
	r, err := run(t, goodScript, srv.URL)
	if err != nil || r.Balance == nil || r.Balance.Remaining != 12.5 {
		t.Fatalf("%+v %v", r, err)
	}
	if len(r.Logs) != 1 || !strings.Contains(r.Logs[0], `"balance":1250`) {
		t.Fatalf("logs %v", r.Logs)
	}
}

func TestScriptUnlimitedAndSync(t *testing.T) {
	r, err := run(t, `export default () => ({ unlimited: true })`, "http://x")
	if err != nil || !r.Balance.Unlimited {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestScriptScriptThrows(t *testing.T) {
	srv := usageServer(t, `{}`)
	_, err := RunBalanceScript(context.Background(), goodScript, srv.URL, "wrong-key")
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("expected upstream HTTP error surfaced, got %v", err)
	}
	if _, err := run(t, `export default function () { throw new Error("boom") }`, ""); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("sync throw: %v", err)
	}
}

func TestScriptBadReturn(t *testing.T) {
	for name, src := range map[string]string{
		"string":     `export default () => "12"`,
		"nan":        `export default () => ({ remaining: NaN })`,
		"text":       `export default () => ({ remaining: "5" })`,
		"no default": `export const x = 1`,
		"undefined":  `export default () => {}`,
	} {
		if _, err := run(t, src, ""); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestScriptSyntaxError(t *testing.T) {
	if _, err := CompileScript("export default function (( {"); err == nil || !strings.Contains(err.Error(), "第 1 行") {
		t.Fatalf("got %v", err)
	}
	if _, err := CompileScript("  "); err == nil {
		t.Fatal("empty script must fail")
	}
	if _, err := CompileScript(strings.Repeat("a", maxScriptBytes+1)); err == nil {
		t.Fatal("oversized script must fail")
	}
}

func TestScriptSandbox(t *testing.T) {
	r, err := run(t, `export default () => ({ remaining: [typeof process, typeof require, typeof window, typeof setTimeout, typeof fs].every(t => t === "undefined") ? 1 : 0 })`, "")
	if err != nil || r.Balance.Remaining != 1 {
		t.Fatalf("sandbox leaks globals: %+v %v", r, err)
	}
	if _, err := run(t, `export default async () => { await fetch("file:///etc/passwd"); return { remaining: 1 } }`, ""); err == nil {
		t.Fatal("file scheme must be rejected")
	}
}

func TestScriptTimeoutInterruptsLoop(t *testing.T) {
	old := scriptTimeout
	scriptTimeout = 200 * time.Millisecond
	defer func() { scriptTimeout = old }()
	started := time.Now()
	_, err := run(t, `export default () => { while (true) {} }`, "")
	if err == nil || !strings.Contains(err.Error(), "中断") || time.Since(started) > 3*time.Second {
		t.Fatalf("loop not interrupted in time: %v after %v", err, time.Since(started))
	}
}

func TestScriptRequestLimit(t *testing.T) {
	srv := usageServer(t, `{}`)
	src := `export default async function ({ baseUrl, apiKey }) {
	  for (let i = 0; i < 10; i++) await fetch(baseUrl, { headers: { Authorization: "Bearer " + apiKey } })
	  return { remaining: 1 }
	}`
	if _, err := run(t, src, srv.URL); err == nil || !strings.Contains(err.Error(), "最多发起") {
		t.Fatalf("got %v", err)
	}
}

func TestScriptPostWithJSONBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 64)
		n, _ := r.Body.Read(buf)
		_, _ = w.Write([]byte(`{"method":"` + r.Method + `","ct":"` + r.Header.Get("Content-Type") + `","body":"` + strings.ReplaceAll(string(buf[:n]), `"`, `'`) + `"}`))
	}))
	defer srv.Close()
	r, err := run(t, `export default async function ({ baseUrl }) {
	  const res = await fetch(baseUrl, { method: "post", body: { k: 1 } })
	  const d = await res.json()
	  console.log(d.method, d.ct, d.body)
	  return { remaining: 1 }
	}`, srv.URL)
	if err != nil || len(r.Logs) != 1 || r.Logs[0] != "POST application/json {'k':1}" {
		t.Fatalf("%+v %v", r.Logs, err)
	}
}

func TestFetchBalanceCustom(t *testing.T) {
	srv := usageServer(t, `{"balance": 300}`)
	u := &store.Upstream{Kind: "custom", BaseURL: srv.URL + "/v1/", APIKey: "secret", BalanceScript: strings.Replace(goodScript, `baseUrl + "/usage"`, `baseUrl + "/"`, 1)}
	b, err := FetchBalance(context.Background(), u)
	if err != nil || b.Remaining != 3 {
		t.Fatalf("%+v %v", b, err)
	}
	u.BalanceScript = ""
	if _, err := FetchBalance(context.Background(), u); err != errNoScript {
		t.Fatalf("empty script should be skipped, got %v", err)
	}
}
