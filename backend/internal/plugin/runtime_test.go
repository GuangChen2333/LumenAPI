package plugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestManager 装载一组插件,不需要数据库:直接填充注册表。
func newTestManager(t *testing.T, plugins ...testPlugin) *Manager {
	t.Helper()
	m := &Manager{reg: NewRegistry(), kvs: map[int64]*KV{}, stats: map[int64]map[Hook]*hookStat{}, lastTick: map[int64]time.Time{}}
	var entries []Entry
	for i, p := range plugins {
		prog, err := Compile(p.src)
		if err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		kv := newKV(nil, int64(i+1), nil)
		prog.Bind(kv)
		entries = append(entries, Entry{ID: int64(i + 1), Name: p.name, Program: prog, Match: p.match, Config: mergeConfig(prog.Meta().Config, p.config), KV: kv})
	}
	m.reg.Set(entries, nil)
	return m
}

type testPlugin struct {
	name, src string
	match     Match
	config    []byte
}

func scope() Scope { return Scope{KeyID: 7, KeyName: "k", Model: "gpt-5", Protocol: ProtoChat} }

func TestPromptInjectionAndTools(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "inject", config: []byte(`{"prefix":"BE BRIEF"}`), src: `
export const meta = { config: { prefix: { type: 'string', label: 'p', default: 'x' } } }
export default {
  prompt(ctx) {
    return {
      system: { append: ctx.config.prefix },
      tools: { add: [{ name: 'lookup', description: 'd' }] },
    }
  },
}`})
	out, halt := m.Prompt(context.Background(), scope(), false, []byte(chatBody))
	if halt != nil {
		t.Fatal(halt)
	}
	doc := parse(t, out.Body)
	if got := doc["messages"].([]any)[0].(map[string]any)["content"]; got != "S\n\nBE BRIEF" {
		t.Errorf("system: %v", got)
	}
	if out.Injected["lookup"] != 1 {
		t.Errorf("injected: %v", out.Injected)
	}
}

func TestPromptSeesPreviousPlugin(t *testing.T) {
	m := newTestManager(t,
		testPlugin{name: "a", src: `export default { prompt() { return { system: { append: 'A' } } } }`},
		testPlugin{name: "b", src: `export default { prompt(ctx) { return { system: { append: 'saw:' + ctx.prompt.system } } } }`},
	)
	out, _ := m.Prompt(context.Background(), scope(), false, []byte(chatBody))
	if got := parse(t, out.Body)["messages"].([]any)[0].(map[string]any)["content"]; got != "S\n\nA\n\nsaw:S\n\nA" {
		t.Errorf("%v", got)
	}
}

func TestMatchScope(t *testing.T) {
	src := `export default { prompt() { return { system: { append: 'X' } } } }`
	m := newTestManager(t,
		testPlugin{name: "only-key-9", src: src, match: Match{Keys: []int64{9}}},
		testPlugin{name: "claude-only", src: src, match: Match{Models: []string{"claude-*"}}},
		testPlugin{name: "anthropic-only", src: src, match: Match{Protocols: []string{ProtoAnthropic}}},
	)
	out, _ := m.Prompt(context.Background(), scope(), false, []byte(chatBody))
	if strings.Contains(string(out.Body), "X") {
		t.Errorf("范围不匹配的插件不应运行: %s", out.Body)
	}
	s := scope()
	s.KeyID, s.Model = 9, "claude-sonnet"
	out, _ = m.Prompt(context.Background(), s, false, []byte(chatBody))
	if n := strings.Count(string(out.Body), "X"); n != 2 { // key 9 与 claude-* 都匹配,anthropic 协议不匹配
		t.Errorf("匹配的插件数不对: %d %s", n, out.Body)
	}
}

func TestRespondAndReject(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "gate", src: `
export default {
  request(ctx) {
    if (ctx.model === 'blocked') return { reject: { status: 429, message: 'no' } }
    if (ctx.model === 'canned') return { respond: { text: 'hi there' } }
  },
}`})
	s := scope()
	s.Model = "blocked"
	_, halt := m.Request(context.Background(), s, false, []byte(`{}`))
	if halt == nil || halt.Status != 429 || halt.Message != "no" {
		t.Errorf("%+v", halt)
	}
	s.Model = "canned"
	_, halt = m.Request(context.Background(), s, false, []byte(`{}`))
	if halt == nil || halt.Respond == nil || halt.Respond.Text != "hi there" {
		t.Errorf("%+v", halt)
	}
	s.Model = "ok"
	if _, halt = m.Request(context.Background(), s, false, []byte(`{}`)); halt != nil {
		t.Errorf("%+v", halt)
	}
}

func TestFailOpenAndFailClosed(t *testing.T) {
	open := testPlugin{name: "open", src: `export default { prompt() { throw new Error('boom') } }`}
	closed := testPlugin{name: "closed", src: `
export const meta = { failClosed: ['prompt'] }
export default { prompt() { throw new Error('boom') } }`}
	if _, halt := newTestManager(t, open).Prompt(context.Background(), scope(), false, []byte(chatBody)); halt != nil {
		t.Errorf("默认应放行: %+v", halt)
	}
	if _, halt := newTestManager(t, closed).Prompt(context.Background(), scope(), false, []byte(chatBody)); halt == nil || halt.Status != 500 {
		t.Errorf("failClosed 应拒绝: %+v", halt)
	}
}

func TestPermissionsGateKVAndFetch(t *testing.T) {
	m := newTestManager(t,
		testPlugin{name: "no-perm", src: `export default { request() { return { body: { kv: typeof kv, fetch: typeof fetch } } } }`},
		testPlugin{name: "perm", src: `
export const meta = { permissions: ['kv', 'fetch'] }
export default { request() { return { body: { kv: typeof kv, fetch: typeof fetch } } } }`},
	)
	out, _ := m.Request(context.Background(), scope(), false, []byte(`{}`))
	body := parse(t, out.Body)
	if body["kv"] != "object" || body["fetch"] != "function" {
		t.Errorf("声明了权限的插件(后运行)应能使用: %v", body)
	}
	out, _ = newTestManager(t, testPlugin{name: "no-perm", src: `export default { request() { return { body: { kv: typeof kv, fetch: typeof fetch } } } }`}).
		Request(context.Background(), scope(), false, []byte(`{}`))
	body = parse(t, out.Body)
	if body["kv"] != "undefined" || body["fetch"] != "undefined" {
		t.Errorf("没声明权限不应有 kv 和 fetch: %v", body)
	}
}

func TestKVCounter(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "count", src: `
export const meta = { permissions: ['kv'] }
export default {
  request() {
    const n = kv.incr('n')
    kv.set('last', { n }, 60)
    return { body: { n } }
  },
}`})
	for i := 1; i <= 3; i++ {
		out, _ := m.Request(context.Background(), scope(), false, []byte(`{}`))
		if got := parse(t, out.Body)["n"]; got != float64(i) {
			t.Fatalf("第 %d 次: %v", i, got)
		}
	}
	if v, ok := m.reg.Entries()[0].KV.Get("last"); !ok || v.(map[string]any)["n"] != float64(3) {
		t.Errorf("%v %v", v, ok)
	}
}

func TestMetaValidation(t *testing.T) {
	for name, src := range map[string]string{
		"bad permission": `export const meta = { permissions: ['fs'] }; export default { request() {} }`,
		"bad tick":       `export const meta = { tick: '5s' }; export default { tick() {} }`,
		"tick no hook":   `export const meta = { tick: '5m' }; export default { request() {} }`,
		"bad failClosed": `export const meta = { failClosed: ['usage'] }; export default { request() {} }`,
		"no hooks":       `export default {}`,
	} {
		if _, err := Compile(src); err == nil {
			t.Errorf("%s 应该报错", name)
		}
	}
}

func TestDeltaAndCompletionAndModels(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "p", src: `
export default {
  delta(ctx) { if (ctx.kind === 'text') return { text: ctx.text.toUpperCase() } },
  completion(ctx) { return { text: ctx.text + '!' } },
  models(ctx) { return { models: ctx.models.filter(m => !m.startsWith('hidden')) } },
}`})
	if text, keep := m.Delta(context.Background(), DeltaInput{Scope: scope(), Kind: DeltaText, Text: "abc"}); !keep || text != "ABC" {
		t.Errorf("%q %v", text, keep)
	}
	if text, _ := m.Delta(context.Background(), DeltaInput{Scope: scope(), Kind: DeltaThinking, Text: "abc"}); text != "abc" {
		t.Errorf("思考增量不应被改写: %q", text)
	}
	if out := m.Completion(context.Background(), CompletionInput{Scope: scope(), Completion: Completion{Text: "hi"}, Rewritable: true}); out.Text == nil || *out.Text != "hi!" {
		t.Errorf("%v", out.Text)
	}
	if out := m.Completion(context.Background(), CompletionInput{Scope: scope(), Completion: Completion{Text: "hi"}}); out.Text != nil {
		t.Errorf("流式回复只能观察: %v", *out.Text)
	}
	if got := m.Models(context.Background(), scope(), []string{"a", "hidden-b", "c"}); len(got) != 2 || got[1] != "c" {
		t.Errorf("%v", got)
	}
}

func TestCallTool(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "t", src: `
export default {
  tool(ctx) {
    if (ctx.name === 'add') return { result: { sum: ctx.args.a + ctx.args.b } }
    return { error: 'unknown tool' }
  },
}`})
	r := m.CallTool(context.Background(), scope(), 1, Call{ID: "c1", Name: "add", Args: map[string]any{"a": 1.0, "b": 2.0}})
	if r.IsError || r.Content != `{"sum":3}` {
		t.Errorf("%+v", r)
	}
	if r := m.CallTool(context.Background(), scope(), 1, Call{ID: "c2", Name: "nope"}); !r.IsError {
		t.Errorf("%+v", r)
	}
	if r := m.CallTool(context.Background(), scope(), 99, Call{ID: "c3", Name: "add"}); !r.IsError {
		t.Errorf("插件不存在应报错: %+v", r)
	}
}

func TestDryRunTrace(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "p", src: `
export default {
  request(ctx) { console.log('seen', ctx.model) },
  prompt() { return { system: { prepend: 'P' } } },
}`})
	res := m.DryRun(context.Background(), scope(), false, []byte(chatBody), nil, nil)
	if len(res.Steps) != 2 || res.Steps[0].Hook != HookRequest || res.Steps[1].Hook != HookPrompt {
		t.Fatalf("%+v", res.Steps)
	}
	if len(res.Steps[0].Logs) != 1 || !strings.Contains(res.Steps[0].Logs[0], "seen") {
		t.Errorf("%v", res.Steps[0].Logs)
	}
	if !strings.Contains(string(res.Body), "P\\n\\nS") {
		t.Errorf("%s", res.Body)
	}
}

func TestInfiniteLoopIsInterrupted(t *testing.T) {
	m := newTestManager(t, testPlugin{name: "loop", src: `export default { request() { while (true) {} } }`})
	start := time.Now()
	_, halt := m.Request(context.Background(), scope(), false, []byte(`{}`))
	if halt != nil || time.Since(start) > 5*time.Second {
		t.Errorf("死循环必须被中断并放行: %v %v", halt, time.Since(start))
	}
}

func TestFetchBudgetResetsPerCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) }))
	defer srv.Close()
	m := newTestManager(t, testPlugin{name: "f", src: `
export const meta = { permissions: ['fetch'] }
export default { request() { return { body: { ok: fetch('` + srv.URL + `').json().ok } } } }`})
	// 沙箱会被复用:每次调用都有自己的请求额度,调用次数可以远超单次上限
	for i := 0; i < 12; i++ {
		out, halt := m.Request(context.Background(), scope(), false, []byte(`{}`))
		if halt != nil || parse(t, out.Body)["ok"] != true {
			t.Fatalf("第 %d 次调用失败: %v %s", i+1, halt, out.Body)
		}
	}
	// 单次调用内仍然受限
	m = newTestManager(t, testPlugin{name: "greedy", src: `
export const meta = { permissions: ['fetch'], failClosed: ['request'] }
export default { request() { for (let i = 0; i < 20; i++) fetch('` + srv.URL + `') } }`})
	if _, halt := m.Request(context.Background(), scope(), false, []byte(`{}`)); halt == nil {
		t.Error("一次调用里超过请求上限必须报错")
	}
}

func TestFailClosedAlsoCoversMalformedPromptResult(t *testing.T) {
	// 返回值格式不对(system 应该是对象)也算处理失败:脱敏类插件不能因此放过未处理的内容
	bad := `export default { prompt() { return { system: 'oops' } } }`
	if _, halt := newTestManager(t, testPlugin{name: "open", src: bad}).Prompt(context.Background(), scope(), false, []byte(chatBody)); halt != nil {
		t.Errorf("默认应放行: %+v", halt)
	}
	closed := "export const meta = { failClosed: ['prompt'] }\n" + bad
	if _, halt := newTestManager(t, testPlugin{name: "closed", src: closed}).Prompt(context.Background(), scope(), false, []byte(chatBody)); halt == nil || halt.Status != 500 {
		t.Errorf("failClosed 应拒绝: %+v", halt)
	}
}
