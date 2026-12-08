// Package plugin 是网关的钩子系统:管理员用 TypeScript 写脚本,在请求生命周期的固定位置改写数据、做决定或做旁路动作。
//
//	export const meta = {
//	  permissions: ['kv', 'fetch'],
//	  config: { prefix: { type: 'string', label: '系统提示前缀', multiline: true } },
//	}
//	export default {
//	  prompt(ctx) {
//	    return { system: { append: ctx.config.prefix } }
//	  },
//	}
//
// 每个钩子是 export default 对象上的同名函数,可以同步返回,也可以返回 Promise(只支持 fetch 这类同步完成的等待)。
// 返回 undefined 表示不改动;返回 { reject: { status, message } } 表示拒绝请求;
// 在 auth、request、prompt 里返回 { respond: { text } } 表示不访问上游,直接作答。
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/lumenapi/lumenapi/internal/upstream"
)

// Hook 是钩子点的名字。
type Hook string

const (
	HookAuth            Hook = "auth"
	HookRequest         Hook = "request"
	HookPrompt          Hook = "prompt"
	HookRoute           Hook = "route"
	HookUpstreamRequest Hook = "upstream_request"
	HookUpstreamError   Hook = "upstream_error"
	HookResponse        Hook = "response"
	HookPrefix          Hook = "prefix"
	HookCompletion      Hook = "completion"
	HookStreamChunk     Hook = "stream_chunk"
	HookDelta           Hook = "delta"
	HookTool            Hook = "tool"
	HookUsage           Hook = "usage"
	HookFinish          Hook = "finish"
	HookModels          Hook = "models"
	HookEvent           Hook = "event"
	HookTick            Hook = "tick"
)

// Hooks 按生命周期顺序列出全部钩子。
var Hooks = []Hook{
	HookAuth, HookRequest, HookRoute, HookPrompt, HookUpstreamRequest, HookUpstreamError,
	HookResponse, HookPrefix, HookCompletion, HookStreamChunk, HookDelta, HookTool, HookUsage, HookFinish,
	HookModels, HookEvent, HookTick,
}

func (h Hook) valid() bool {
	for _, k := range Hooks {
		if k == h {
			return true
		}
	}
	return false
}

const (
	hookTimeout   = 2 * time.Second // 单次钩子调用的时限
	fetchTimeout  = 12 * time.Second
	chunkTimeout  = 200 * time.Millisecond
	toolTimeout   = 30 * time.Second
	tickTimeout   = 10 * time.Second
	maxPoolSize   = 8
	maxResultSize = 32 << 20
)

// limitFor 返回钩子的执行时限。允许 fetch 的插件要等外部请求,时限放宽(流式事件除外)。
func limitFor(h Hook, fetch bool) time.Duration {
	switch h {
	case HookStreamChunk, HookDelta:
		return chunkTimeout
	case HookTool:
		return toolTimeout
	case HookTick:
		return tickTimeout
	}
	if fetch {
		return fetchTimeout
	}
	return hookTimeout
}

// Program 是编译后的插件:一份 JS 源码加它声明的钩子。
type Program struct {
	js    string
	meta  Meta
	hooks map[Hook]bool
	pool  chan *instance

	mu sync.RWMutex
	kv *KV
}

// instance 是装载好脚本的一个沙箱,同一时刻只被一个请求使用。
type instance struct {
	sb    *upstream.Sandbox
	funcs map[Hook]goja.Callable
}

// Compile 编译并试装载插件,返回它声明了哪些钩子。语法错误、没有默认导出对象都会报错。
func Compile(ts string) (*Program, error) {
	js, err := upstream.CompileScript(ts)
	if err != nil {
		return nil, err
	}
	p := &Program{js: js, pool: make(chan *instance, maxPoolSize)}
	in, meta, err := p.load()
	if err != nil {
		return nil, err
	}
	p.meta = meta
	p.hooks = map[Hook]bool{}
	for h := range in.funcs {
		p.hooks[h] = true
	}
	if len(p.hooks) == 0 {
		return nil, errors.New("插件没有定义任何钩子,可用钩子:" + hookList())
	}
	for _, h := range meta.FailClosed {
		if !p.hooks[Hook(h)] {
			return nil, fmt.Errorf("meta.failClosed 里的 %q 不是这个插件定义的钩子", h)
		}
	}
	if meta.TickEvery > 0 && !p.hooks[HookTick] {
		return nil, errors.New("meta.tick 已设置,但插件没有定义 tick 钩子")
	}
	p.pool <- in
	return p, nil
}

func hookList() string {
	s := ""
	for i, h := range Hooks {
		if i > 0 {
			s += "、"
		}
		s += string(h)
	}
	return s
}

// Bind 把插件的键值存储接到程序上。之前装载的沙箱没有 kv,全部丢弃。
func (p *Program) Bind(kv *KV) {
	p.mu.Lock()
	p.kv = kv
	p.mu.Unlock()
	for {
		select {
		case <-p.pool:
		default:
			return
		}
	}
}

// Meta 返回插件声明的元信息。
func (p *Program) Meta() Meta { return p.meta }

// Has 报告插件是否定义了某个钩子。
func (p *Program) Has(h Hook) bool { return p.hooks[h] }

// DeclaredHooks 按生命周期顺序返回插件定义的钩子。
func (p *Program) DeclaredHooks() []Hook {
	var out []Hook
	for _, h := range Hooks {
		if p.hooks[h] {
			out = append(out, h)
		}
	}
	return out
}

func (p *Program) failClosed(h Hook) bool {
	for _, f := range p.meta.FailClosed {
		if Hook(f) == h {
			return true
		}
	}
	return false
}

func (p *Program) load() (*instance, Meta, error) {
	// fetch 随沙箱的 ctx 取消而中断,沙箱要被反复复用,所以不能绑定某一次请求的 ctx
	sb := upstream.NewSandbox(context.Background())
	// 脚本顶层代码运行时没有 fetch 和 kv,读出 meta 后再按权限装上
	fetch := sb.VM.Get("fetch")
	_ = sb.VM.Set("fetch", goja.Undefined())
	stop := sb.Limit(hookTimeout)
	defer stop()
	if _, err := sb.VM.RunString("var module={exports:{}};var exports=module.exports;\n" + p.js); err != nil {
		return nil, Meta{}, upstream.DescribeError(err)
	}
	exports := sb.VM.Get("module").ToObject(sb.VM).Get("exports")
	obj, ok := exports.(*goja.Object)
	if !ok {
		return nil, Meta{}, errors.New("插件需要 export default 一个对象")
	}
	var meta Meta
	if m := obj.Get("meta"); m != nil && !goja.IsUndefined(m) {
		var err error
		if meta, err = readMeta(sb.VM, m); err != nil {
			return nil, Meta{}, err
		}
	}
	if d := obj.Get("default"); d != nil && !goja.IsUndefined(d) {
		if o, ok := d.(*goja.Object); ok {
			obj = o
			if m := obj.Get("meta"); m != nil && !goja.IsUndefined(m) && meta.Name == "" && len(meta.Permissions) == 0 {
				var err error
				if meta, err = readMeta(sb.VM, m); err != nil {
					return nil, Meta{}, err
				}
			}
		}
	}
	in := &instance{sb: sb, funcs: map[Hook]goja.Callable{}}
	for _, h := range Hooks {
		v := obj.Get(string(h))
		if v == nil || goja.IsUndefined(v) {
			continue
		}
		fn, ok := goja.AssertFunction(v)
		if !ok {
			return nil, Meta{}, fmt.Errorf("钩子 %s 必须是函数", h)
		}
		in.funcs[h] = fn
	}
	if meta.Allows("fetch") {
		_ = sb.VM.Set("fetch", fetch)
	}
	p.mu.RLock()
	kv := p.kv
	p.mu.RUnlock()
	if meta.Allows("kv") && kv != nil {
		_ = sb.VM.Set("kv", kv.object(sb.VM))
	}
	return in, meta, nil
}

// readMeta 用脚本里的 JSON.stringify 取出 meta,这样 meta.config 里各项的书写顺序不会丢。
func readMeta(vm *goja.Runtime, v goja.Value) (Meta, error) {
	stringify, ok := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	if !ok {
		return Meta{}, errors.New("沙箱里没有 JSON.stringify")
	}
	s, err := stringify(goja.Undefined(), v)
	if err != nil {
		return Meta{}, fmt.Errorf("meta 无法序列化:%v", upstream.DescribeError(err))
	}
	if goja.IsUndefined(s) {
		return Meta{}, nil
	}
	return parseMeta([]byte(s.String()))
}

func (p *Program) acquire() (*instance, error) {
	select {
	case in := <-p.pool:
		return in, nil
	default:
		in, _, err := p.load()
		return in, err
	}
}

func (p *Program) release(in *instance) {
	select {
	case p.pool <- in:
	default:
	}
}

// Result 是一次钩子调用的返回。
type Result struct {
	// Value 是脚本返回值导出后的数据,nil 表示不改动。
	Value map[string]any
	// Logs 是这次调用里 console 的输出。
	Logs []string
	// Err 是脚本出错或超时,调用方应记录后跳过这个插件。
	Err  error
	Took time.Duration
}

// Call 用 input 调用钩子。插件没有定义该钩子时返回 nil。
func (p *Program) Call(h Hook, input map[string]any) *Result {
	if !p.Has(h) {
		return nil
	}
	started := time.Now()
	res := &Result{}
	in, err := p.acquire()
	if err != nil {
		res.Err = err
		res.Took = time.Since(started)
		return res
	}
	in.sb.ResetRequests()
	stop := in.sb.Limit(limitFor(h, p.meta.Allows("fetch")))
	val, err := in.call(h, input)
	stop()
	res.Logs = in.sb.Logs()
	res.Took = time.Since(started)
	if err != nil {
		res.Err = err
		// 被中断过的沙箱状态不可信,丢弃
		return res
	}
	in.sb.ClearInterrupt()
	res.Value, res.Err = exportMap(val)
	p.release(in)
	return res
}

func (in *instance) call(h Hook, input map[string]any) (any, error) {
	fn := in.funcs[h]
	ret, err := fn(goja.Undefined(), in.sb.VM.ToValue(input))
	if err != nil {
		return nil, upstream.DescribeError(err)
	}
	exp := ret.Export()
	if pr, ok := exp.(*goja.Promise); ok {
		switch pr.State() {
		case goja.PromiseStateFulfilled:
			return pr.Result().Export(), nil
		case goja.PromiseStateRejected:
			return nil, fmt.Errorf("脚本抛出错误:%s", upstream.Describe(pr.Result()))
		default:
			return nil, errors.New("钩子没有在时限内返回(不支持 setTimeout 等异步等待)")
		}
	}
	return exp, nil
}

func exportMap(v any) (map[string]any, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case map[string]any:
		raw, err := json.Marshal(t)
		if err != nil {
			return nil, errors.New("返回值无法序列化为 JSON")
		}
		if len(raw) > maxResultSize {
			return nil, errors.New("返回值过大")
		}
		return t, nil
	default:
		return nil, errors.New("钩子需要返回对象或 undefined")
	}
}

// ---- 按插件管理 -------------------------------------------------------------

// Entry 是一个已装载的插件。
type Entry struct {
	ID      int64
	Name    string
	Program *Program
	Match   Match
	Config  map[string]any
	KV      *KV
}

// Registry 保存当前启用的插件,读多写少。
type Registry struct {
	mu      sync.RWMutex
	entries []Entry
	// broken 记录编译失败的插件,方便后台展示
	broken map[int64]string
}

func NewRegistry() *Registry { return &Registry{broken: map[int64]string{}} }

// Set 整体替换启用的插件列表。
func (r *Registry) Set(entries []Entry, broken map[int64]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = entries
	if broken == nil {
		broken = map[int64]string{}
	}
	r.broken = broken
}

// Active 返回按执行顺序排列的、定义了钩子 h 且作用范围包含 scope 的插件。scope 为 nil 时不按范围过滤。
func (r *Registry) Active(h Hook, scope *Scope) []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Entry
	for _, e := range r.entries {
		if e.Program.Has(h) && (scope == nil || e.Match.Allows(*scope)) {
			out = append(out, e)
		}
	}
	return out
}

// Entries 返回全部已装载的插件。
func (r *Registry) Entries() []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Entry(nil), r.entries...)
}

// Broken 返回装载失败的原因。
func (r *Registry) Broken() map[int64]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[int64]string, len(r.broken))
	for k, v := range r.broken {
		out[k] = v
	}
	return out
}

// Any 报告是否有插件定义了钩子 h,用于在热路径上跳过不必要的工作。
func (r *Registry) Any(h Hook) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		if e.Program.Has(h) {
			return true
		}
	}
	return false
}
