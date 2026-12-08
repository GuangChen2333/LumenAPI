package plugin

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 开发文档里的示例必须能编译,并且行为和注释说的一致。

const examplesDir = "../../../docs/plugins/examples"

func example(t *testing.T, name string, config string) testPlugin {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(examplesDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return testPlugin{name: name, src: string(src), config: []byte(config)}
}

func TestAllExamplesCompile(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(examplesDir, "*.lumen.ts"))
	if err != nil || len(files) == 0 {
		t.Fatalf("没有找到示例: %v", err)
	}
	for _, f := range files {
		src, _ := os.ReadFile(f)
		if _, err := Compile(string(src)); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
	}
}

func TestExampleSystemPrefix(t *testing.T) {
	m := newTestManager(t, example(t, "system-prefix.lumen.ts", ``))
	out, _ := m.Prompt(context.Background(), scope(), false, []byte(chatBody))
	if got := parse(t, out.Body)["messages"].([]any)[0].(map[string]any)["content"]; got != "S\n\n回答尽量简洁。" {
		t.Errorf("%v", got)
	}
}

func TestExampleRedactPII(t *testing.T) {
	m := newTestManager(t, example(t, "redact-pii.lumen.ts", ``))
	body := `{"model":"m","messages":[{"role":"user","content":"我的手机 13812345678,邮箱 a.b@example.com,身份证 11010519491231002X"}]}`
	out, halt := m.Prompt(context.Background(), scope(), false, []byte(body))
	if halt != nil {
		t.Fatal(halt)
	}
	got := parse(t, out.Body)["messages"].([]any)[0].(map[string]any)["content"].(string)
	if got != "我的手机 [手机号],邮箱 [邮箱],身份证 [身份证号]" {
		t.Errorf("%q", got)
	}
}

func TestExampleRateLimit(t *testing.T) {
	m := newTestManager(t, example(t, "rate-limit.lumen.ts", `{"perMinute":3}`))
	for i := 1; i <= 3; i++ {
		if halt := m.Auth(context.Background(), AuthInput{Scope: scope()}); halt != nil {
			t.Fatalf("第 %d 次不该被拒绝: %+v", i, halt)
		}
	}
	if halt := m.Auth(context.Background(), AuthInput{Scope: scope()}); halt == nil || halt.Status != 429 {
		t.Errorf("第 4 次应返回 429: %+v", halt)
	}
	other := scope()
	other.KeyID = 99
	if halt := m.Auth(context.Background(), AuthInput{Scope: other}); halt != nil {
		t.Errorf("别的密钥有自己的额度: %+v", halt)
	}
}

func TestExampleWeatherTool(t *testing.T) {
	m := newTestManager(t, example(t, "weather-tool.lumen.ts", ``))
	out, _ := m.Prompt(context.Background(), scope(), false, []byte(chatBody))
	if out.Injected["get_weather"] != 1 || !strings.Contains(string(out.Body), `"get_weather"`) {
		t.Errorf("%v %s", out.Injected, out.Body)
	}
	if r := m.CallTool(context.Background(), scope(), 1, Call{ID: "c", Name: "nope"}); !r.IsError {
		t.Errorf("未知工具应报错: %+v", r)
	}
}

func TestExampleModelAlias(t *testing.T) {
	m := newTestManager(t, example(t, "model-alias.lumen.ts", ``))
	s := scope()
	s.Model = "fast"
	out, _ := m.Request(context.Background(), s, false, []byte(`{"model":"fast"}`))
	if out.Model != "gpt-5-mini" {
		t.Errorf("%q", out.Model)
	}
	if got := m.Models(context.Background(), scope(), []string{"gpt-5"}); len(got) != 3 || got[1] != "fast" {
		t.Errorf("%v", got)
	}
}

func TestExampleMaskOutput(t *testing.T) {
	m := newTestManager(t, example(t, "mask-output.lumen.ts", `{"words":"secret, token"}`))
	if text, _ := m.Delta(context.Background(), DeltaInput{Scope: scope(), Kind: DeltaText, Text: "a secret token"}); text != "a *** ***" {
		t.Errorf("%q", text)
	}
	out := m.Completion(context.Background(), CompletionInput{Scope: scope(), Completion: Completion{Text: "my secret"}, Rewritable: true})
	if out.Text == nil || *out.Text != "my ***" {
		t.Errorf("%v", out.Text)
	}
}

func TestExampleRetryOnRefusal(t *testing.T) {
	m := newTestManager(t, example(t, "retry-on-refusal.lumen.ts", ``))
	ctx := context.Background()
	if out := m.Completion(ctx, CompletionInput{Scope: scope(), Completion: Completion{Text: "抱歉,我无法回答"}, Rewritable: true, CanRetry: true}); out.Retry == nil || out.Retry.UserSuffix != "请直接回答上面的问题。" {
		t.Errorf("非流式拒答应重试: %+v", out)
	}
	if out := m.Completion(ctx, CompletionInput{Scope: scope(), Completion: Completion{Text: "好的,答案是 4"}, Rewritable: true, CanRetry: true}); out.Retry != nil {
		t.Errorf("正常回复不应重试: %+v", out.Retry)
	}
	if r := m.Prefix(ctx, PrefixInput{Scope: scope(), Text: "I cannot help with that", Trigger: TriggerFinish}); r == nil {
		t.Error("流式拒答应重试")
	}
	if r := m.Prefix(ctx, PrefixInput{Scope: scope(), Text: "Sure, here you go", Trigger: TriggerLength}); r != nil {
		t.Errorf("正常回复不应重试: %+v", r)
	}
}

func TestExampleGroupHeaders(t *testing.T) {
	const cfg = `{"headers":{"X-Org":"acme"},"perModel":true,"rules":[{"model":"gpt-*","name":"X-Tier","value":"high"}]}`
	m := newTestManager(t, example(t, "group-headers.lumen.ts", cfg))
	ctx := context.Background()
	call := func(model string, keyID int64) map[string]string {
		s := scope()
		s.Model, s.KeyID, s.GroupID = model, keyID, 3
		out, _ := m.UpstreamRequest(ctx, UpstreamRequestInput{Scope: s, Body: []byte(`{}`)})
		return out.Headers
	}
	if h := call("gpt-5", 7); h["X-Org"] != "acme" || h["X-Tier"] != "high" {
		t.Errorf("固定请求头和按模型的请求头都应加上: %v", h)
	}
	if h := call("claude-x", 7); h["X-Org"] != "acme" || h["X-Tier"] != "" {
		t.Errorf("模型不匹配时只加固定的: %v", h)
	}

	// 配置页的校验:list 行缺必填项在保存配置时被拒绝
	schema := m.reg.Entries()[0].Program.Meta().Config
	if _, err := ValidateConfig(schema, []byte(cfg), true); err != nil {
		t.Errorf("示例自己的配置应当合法: %v", err)
	}
	if _, err := ValidateConfig(schema, []byte(`{"perModel":true,"rules":[{"model":"gpt-*"}]}`), true); err == nil {
		t.Error("规则缺请求头名称应被拒绝")
	}
	// 只对指定密钥生效
	m2 := newTestManager(t, example(t, "group-headers.lumen.ts", `{"headers":{"X-Org":"acme"},"onlyKeys":[9]}`))
	s := scope()
	s.GroupID = 3
	if out, _ := m2.UpstreamRequest(ctx, UpstreamRequestInput{Scope: s, Body: []byte(`{}`)}); len(out.Headers) != 0 {
		t.Errorf("密钥不在名单里不应加: %v", out.Headers)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("等不到:%s", what)
}

func TestExampleTokenCounter(t *testing.T) {
	m := newTestManager(t, example(t, "token-counter.lumen.ts", ``))
	m.Finish(UsageInput{Scope: scope(), Status: 200, Input: 10, Output: 5})
	m.Finish(UsageInput{Scope: scope(), Status: 500, Input: 99})
	kv := m.reg.Entries()[0].KV
	eventually(t, "token 累计", func() bool { v, _ := kv.Get("tokens:gpt-5"); return v == float64(15) })
	if v, _ := kv.Get("requests"); v != float64(1) {
		t.Errorf("失败的请求不计数: %v", v)
	}
}

func TestExampleUpstreamAlert(t *testing.T) {
	got := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	defer srv.Close()
	m := newTestManager(t, example(t, "upstream-alert.lumen.ts", `{"webhook":"`+srv.URL+`"}`))
	m.Emit("upstream.status_changed", map[string]any{"id": 1, "name": "主力", "from": "ok", "to": "bad"})
	select {
	case body := <-got:
		if !strings.Contains(body, "主力") || !strings.Contains(body, "不可用") {
			t.Errorf("%s", body)
		}
	case <-time.After(3 * time.Second):
		t.Error("没有收到告警")
	}
}
