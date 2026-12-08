package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

// Manager 把数据库里的插件装载进 Registry,并为网关提供各钩子的调用入口。
type Manager struct {
	st  *store.Store
	reg *Registry

	kvMu sync.Mutex
	kvs  map[int64]*KV

	logMu  sync.Mutex
	logBuf []store.PluginLog

	statMu sync.Mutex
	stats  map[int64]map[Hook]*hookStat

	tickMu   sync.Mutex
	lastTick map[int64]time.Time
}

type hookStat struct {
	Calls, Errors int64
	TotalMS       float64
	LastError     string
	LastAt        time.Time
}

func NewManager(st *store.Store) *Manager {
	return &Manager{st: st, reg: NewRegistry(), kvs: map[int64]*KV{}, stats: map[int64]map[Hook]*hookStat{}, lastTick: map[int64]time.Time{}}
}

// Reload 重新读取并编译所有启用的插件。编译失败的插件不会装载,原因可在后台看到。
func (m *Manager) Reload(ctx context.Context) error {
	list, err := m.st.ListPlugins(ctx)
	if err != nil {
		return err
	}
	var entries []Entry
	broken := map[int64]string{}
	keep := map[int64]bool{}
	for _, p := range list {
		if !p.Enabled {
			continue
		}
		prog, err := Compile(p.Source)
		if err != nil {
			broken[p.ID] = err.Error()
			continue
		}
		kv, err := m.kvFor(ctx, p.ID)
		if err != nil {
			return err
		}
		keep[p.ID] = true
		prog.Bind(kv)
		name := p.Name
		if name == "" {
			name = prog.Meta().Name
		}
		entries = append(entries, Entry{
			ID: p.ID, Name: name, Program: prog, Match: matchFrom(p.Match),
			Config: mergeConfig(prog.Meta().Config, p.Config), KV: kv,
		})
	}
	m.reg.Set(entries, broken)
	m.kvMu.Lock()
	for id, kv := range m.kvs {
		if !keep[id] {
			_ = kv.Flush(ctx)
			delete(m.kvs, id)
		}
	}
	m.kvMu.Unlock()
	return nil
}

func (m *Manager) kvFor(ctx context.Context, id int64) (*KV, error) {
	m.kvMu.Lock()
	defer m.kvMu.Unlock()
	if kv, ok := m.kvs[id]; ok {
		return kv, nil
	}
	loaded, err := m.st.LoadPluginKV(ctx, id)
	if err != nil {
		return nil, err
	}
	kv := newKV(m.st, id, loaded)
	m.kvs[id] = kv
	return kv, nil
}

// KVOf 返回一个已装载插件的键值存储,用于后台查看和清空。
func (m *Manager) KVOf(id int64) *KV {
	m.kvMu.Lock()
	defer m.kvMu.Unlock()
	return m.kvs[id]
}

func (m *Manager) Broken() map[int64]string { return m.reg.Broken() }

// Loaded 返回已装载插件声明的元信息和钩子,后台据此显示配置表单和钩子标签。
func (m *Manager) Loaded() map[int64]Loaded {
	out := map[int64]Loaded{}
	for _, e := range m.reg.Entries() {
		out[e.ID] = Loaded{Meta: e.Program.Meta(), Hooks: e.Program.DeclaredHooks()}
	}
	return out
}

// Loaded 是一个已装载插件的摘要。
type Loaded struct {
	Meta  Meta
	Hooks []Hook
}

// Has 报告是否有插件定义了钩子 h。
func (m *Manager) Has(h Hook) bool { return m.reg.Any(h) }

// HasFor 报告是否有作用范围包含 scope 的插件定义了钩子 h。
func (m *Manager) HasFor(h Hook, scope Scope) bool { return len(m.reg.Active(h, &scope)) > 0 }

// Run 在后台定期写回日志和键值、触发 tick 钩子,直到 ctx 结束。
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			flush, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			m.Flush(flush)
			cancel()
			return
		case <-t.C:
			m.Flush(ctx)
			m.tick()
		}
	}
}

// Flush 把攒下的日志和键值写入数据库。
func (m *Manager) Flush(ctx context.Context) {
	m.FlushLogs(ctx)
	m.kvMu.Lock()
	kvs := make([]*KV, 0, len(m.kvs))
	for _, kv := range m.kvs {
		kvs = append(kvs, kv)
	}
	m.kvMu.Unlock()
	for _, kv := range kvs {
		if err := kv.Flush(ctx); err != nil {
			log.Printf("写入插件键值失败: %v", err)
		}
	}
}

func (m *Manager) tick() {
	now := time.Now()
	for _, e := range m.reg.Active(HookTick, nil) {
		every := e.Program.Meta().TickEvery
		if every <= 0 {
			continue
		}
		m.tickMu.Lock()
		last, seen := m.lastTick[e.ID]
		due := seen && now.Sub(last) >= every
		if !seen {
			m.lastTick[e.ID] = now // 装载后等满一个间隔再首次触发
		} else if due {
			m.lastTick[e.ID] = now
		}
		m.tickMu.Unlock()
		if !due {
			continue
		}
		go func(e Entry) {
			in := map[string]any{"now": now.Format(time.RFC3339), "config": e.Config}
			res := e.Program.Call(HookTick, in)
			m.note(e, HookTick, res)
		}(e)
	}
}

// ---- 拒绝与直接作答 ---------------------------------------------------------

// Respond 是插件要求不访问上游、直接作答。
type Respond struct {
	Text         string
	FinishReason string
	// Raw 为 true 时按 Status 和 Body 原样返回
	Raw    bool
	Status int
	Body   any
}

// Halt 表示插件终止了请求:拒绝(Respond 为 nil)或直接作答。
type Halt struct {
	Status  int
	Message string
	Respond *Respond
}

func (h *Halt) Error() string { return h.Message }

func parseHalt(v map[string]any, allowRespond bool) *Halt {
	if r, ok := v["reject"].(map[string]any); ok {
		out := &Halt{Status: 403, Message: "请求被插件拒绝"}
		if s, ok := toInt(r["status"]); ok && s >= 400 && s < 600 {
			out.Status = s
		}
		if m, ok := r["message"].(string); ok && m != "" {
			out.Message = m
		}
		return out
	}
	if r, ok := v["respond"].(map[string]any); ok && allowRespond {
		resp := &Respond{Text: str(r["text"]), FinishReason: str(r["finish_reason"])}
		if b, ok := r["body"]; ok && b != nil {
			resp.Raw, resp.Body, resp.Status = true, b, 200
			if s, ok := toInt(r["status"]); ok && s >= 100 && s < 600 {
				resp.Status = s
			}
		}
		return &Halt{Respond: resp}
	}
	return nil
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case int:
		return n, true
	case float64:
		return int(n), true
	}
	return 0, false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

// ---- 调用与记录 -------------------------------------------------------------

// TraceStep 记录试运行时一个插件在一个钩子上的执行结果。
type TraceStep struct {
	PluginID int64          `json:"plugin_id"`
	Plugin   string         `json:"plugin"`
	Hook     Hook           `json:"hook"`
	TookMS   float64        `json:"took_ms"`
	Error    string         `json:"error,omitempty"`
	Logs     []string       `json:"logs"`
	Output   map[string]any `json:"output"`
	Body     any            `json:"body,omitempty"`
}

type ctxKey int

const traceKey ctxKey = iota

type trace struct{ steps []TraceStep }

func traceFrom(ctx context.Context) *trace {
	t, _ := ctx.Value(traceKey).(*trace)
	return t
}

// run 依次调用定义了钩子 h 的插件。每个插件的返回值交给 apply 合并;apply 返回 false 时停止后续插件。
// 插件出错或超时只记一条日志然后跳过,不影响请求;声明了 failClosed 的钩子出错时拒绝请求。
// snap 在每个插件处理完后给出当前数据的快照,仅用于试运行。
func (m *Manager) run(ctx context.Context, h Hook, scope *Scope, allowRespond bool, input func() map[string]any, apply func(Entry, map[string]any) bool, snap func() any) *Halt {
	tr := traceFrom(ctx)
	for _, e := range m.reg.Active(h, scope) {
		in := input()
		in["config"] = e.Config
		res := e.Program.Call(h, in)
		if res == nil {
			continue
		}
		m.note(e, h, res)
		step := TraceStep{PluginID: e.ID, Plugin: e.Name, Hook: h, TookMS: float64(res.Took.Microseconds()) / 1000, Logs: res.Logs, Output: res.Value}
		if res.Err != nil {
			step.Error = res.Err.Error()
		}
		if res.Err != nil {
			if tr != nil {
				tr.steps = append(tr.steps, step)
			}
			if e.Program.failClosed(h) {
				return &Halt{Status: 500, Message: fmt.Sprintf("插件 %s 出错,请求被拒绝", e.Name)}
			}
			continue
		}
		var halt *Halt
		cont := true
		if res.Value != nil {
			if halt = parseHalt(res.Value, allowRespond); halt == nil {
				cont = apply(e, res.Value)
			}
		}
		if tr != nil {
			if snap != nil {
				step.Body = snap()
			}
			tr.steps = append(tr.steps, step)
		}
		if halt != nil {
			return halt
		}
		if !cont {
			break
		}
	}
	return nil
}

// note 把一次调用的错误和 console 输出攒起来,批量写入数据库,并更新调用统计。
func (m *Manager) note(e Entry, h Hook, res *Result) {
	if res == nil {
		return
	}
	m.statMu.Lock()
	byHook := m.stats[e.ID]
	if byHook == nil {
		byHook = map[Hook]*hookStat{}
		m.stats[e.ID] = byHook
	}
	st := byHook[h]
	if st == nil {
		st = &hookStat{}
		byHook[h] = st
	}
	st.Calls++
	st.TotalMS += float64(res.Took.Microseconds()) / 1000
	st.LastAt = time.Now()
	if res.Err != nil {
		st.Errors++
		st.LastError = res.Err.Error()
	}
	m.statMu.Unlock()

	var add []store.PluginLog
	if res.Err != nil {
		add = append(add, store.PluginLog{PluginID: e.ID, Hook: string(h), Level: "error", Message: res.Err.Error()})
	}
	for _, l := range res.Logs {
		add = append(add, store.PluginLog{PluginID: e.ID, Hook: string(h), Level: "log", Message: l})
	}
	if len(add) == 0 {
		return
	}
	m.logMu.Lock()
	m.logBuf = append(m.logBuf, add...)
	if len(m.logBuf) > 500 {
		m.logBuf = m.logBuf[len(m.logBuf)-500:]
	}
	m.logMu.Unlock()
}

// noteError 记录一条不是脚本抛出的错误,例如返回值格式不对。
func (m *Manager) noteError(e Entry, h Hook, msg string) {
	m.note(e, h, &Result{Err: fmt.Errorf("%s", msg)})
}

// HookStats 是一个钩子的调用统计。
type HookStats struct {
	Calls     int64   `json:"calls"`
	Errors    int64   `json:"errors"`
	AvgMS     float64 `json:"avg_ms"`
	LastError string  `json:"last_error"`
}

// Stats 返回一个插件各钩子的调用统计(进程启动以来)。
func (m *Manager) Stats(id int64) map[string]HookStats {
	m.statMu.Lock()
	defer m.statMu.Unlock()
	out := map[string]HookStats{}
	for h, s := range m.stats[id] {
		hs := HookStats{Calls: s.Calls, Errors: s.Errors, LastError: s.LastError}
		if s.Calls > 0 {
			hs.AvgMS = s.TotalMS / float64(s.Calls)
		}
		out[string(h)] = hs
	}
	return out
}

// FlushLogs 把攒下的日志写入数据库。
func (m *Manager) FlushLogs(ctx context.Context) {
	m.logMu.Lock()
	batch := m.logBuf
	m.logBuf = nil
	m.logMu.Unlock()
	if len(batch) == 0 {
		return
	}
	if err := m.st.AddPluginLogs(ctx, batch); err != nil {
		log.Printf("写入插件日志失败: %v", err)
	}
}

func keyInfo(s Scope) map[string]any { return map[string]any{"id": s.KeyID, "name": s.KeyName} }

// ---- 各钩子的类型化入口 -----------------------------------------------------

// AuthInput 是 auth 钩子能看到的调用者信息。
type AuthInput struct {
	Scope   Scope
	Path    string
	Method  string
	IP      string
	Headers map[string]string
}

// Auth 在密钥校验通过后调用。返回非 nil 表示拒绝或直接作答。
func (m *Manager) Auth(ctx context.Context, in AuthInput) *Halt {
	return m.run(ctx, HookAuth, &in.Scope, true, func() map[string]any {
		return map[string]any{
			"key": keyInfo(in.Scope), "protocol": in.Scope.Protocol, "path": in.Path, "method": in.Method, "ip": in.IP, "headers": in.Headers,
		}
	}, func(Entry, map[string]any) bool { return true }, nil)
}

// RequestOutput 是 request 钩子合并后的结果。
type RequestOutput struct {
	Model string
	Body  []byte
}

// Request 在解析出模型后、协议转换前调用。插件可以改写请求体和模型名。
// 请求体不是 JSON 时,脚本拿到的 body 为 null,只能改 model 或拒绝。
func (m *Manager) Request(ctx context.Context, scope Scope, stream bool, body []byte) (RequestOutput, *Halt) {
	out := RequestOutput{Model: scope.Model, Body: body}
	halt := m.run(ctx, HookRequest, &scope, true, func() map[string]any {
		var cur any
		_ = json.Unmarshal(out.Body, &cur)
		return map[string]any{"protocol": scope.Protocol, "model": out.Model, "stream": stream, "body": cur, "key": keyInfo(scope)}
	}, func(_ Entry, v map[string]any) bool {
		if s, ok := v["model"].(string); ok && s != "" {
			out.Model = s
			scope.Model = s
		}
		if b, ok := v["body"]; ok && b != nil {
			if raw, err := json.Marshal(b); err == nil && len(raw) <= maxResultSize {
				out.Body = raw
			}
		}
		return true
	}, func() any {
		var cur any
		_ = json.Unmarshal(out.Body, &cur)
		return cur
	})
	return out, halt
}

// PromptOutput 是 prompt 钩子合并后的结果。
type PromptOutput struct {
	Body []byte
	// Injected 是被插件新加进请求的工具,值是提供它的插件。模型调用这些工具时由网关交给该插件的 tool 钩子执行。
	Injected map[string]int64
}

// Prompt 在 request 之后调用:插件读到归一化的提示词视图,返回声明式操作,由网关落到各协议的请求体上。
func (m *Manager) Prompt(ctx context.Context, scope Scope, stream bool, body []byte) (PromptOutput, *Halt) {
	out := PromptOutput{Body: body, Injected: map[string]int64{}}
	halt := m.run(ctx, HookPrompt, &scope, true, func() map[string]any {
		view, err := ReadView(scope.Protocol, out.Body)
		if err != nil {
			return map[string]any{"prompt": nil, "protocol": scope.Protocol, "model": scope.Model, "stream": stream, "key": keyInfo(scope)}
		}
		return map[string]any{"prompt": view, "protocol": scope.Protocol, "model": scope.Model, "stream": stream, "key": keyInfo(scope)}
	}, func(e Entry, v map[string]any) bool {
		ops, err := ParseOps(v)
		if err != nil {
			m.noteError(e, HookPrompt, err.Error())
			if e.Program.failClosed(HookPrompt) {
				out.Body = nil
			}
			return true
		}
		before := map[string]bool{}
		if ops.Tools != nil {
			cur, _ := ReadView(scope.Protocol, out.Body)
			for _, n := range cur.Tools {
				before[n] = true
			}
		}
		next, err := ApplyOps(scope.Protocol, out.Body, ops)
		if err != nil {
			m.noteError(e, HookPrompt, err.Error())
			if e.Program.failClosed(HookPrompt) {
				out.Body = nil
			}
			return true
		}
		if ops.Tools != nil {
			after, _ := ReadView(scope.Protocol, next)
			now := map[string]bool{}
			for _, n := range after.Tools {
				now[n] = true
			}
			for _, t := range ops.Tools.Add {
				if now[t.Name] && !before[t.Name] {
					out.Injected[t.Name] = e.ID
				}
			}
			for _, n := range ops.Tools.Remove {
				delete(out.Injected, n)
			}
		}
		out.Body = next
		return true
	}, func() any {
		var cur any
		_ = json.Unmarshal(out.Body, &cur)
		return cur
	})
	if out.Body == nil && halt == nil {
		return out, &Halt{Status: 500, Message: "提示词处理失败,请求被拒绝"}
	}
	return out, halt
}

// UpstreamInfo 是传给 route 等钩子的上游摘要。
type UpstreamInfo struct {
	ID         int64
	Name       string
	Multiplier float64
	Tier       int
}

// Route 在调度选出候选上游后调用。插件返回 { order: [id...] } 时按该顺序重排,
// 不在列表里的上游被剔除;返回的 id 不在候选里会被忽略。结果为空时保持原样。
func (m *Manager) Route(ctx context.Context, scope Scope, cands []UpstreamInfo) ([]int64, *Halt) {
	ids := make([]int64, len(cands))
	byID := map[int64]UpstreamInfo{}
	for i, c := range cands {
		ids[i] = c.ID
		byID[c.ID] = c
	}
	halt := m.run(ctx, HookRoute, &scope, false, func() map[string]any {
		list := make([]map[string]any, len(ids))
		for i, id := range ids {
			c := byID[id]
			list[i] = map[string]any{"id": c.ID, "name": c.Name, "multiplier": c.Multiplier, "tier": c.Tier}
		}
		return map[string]any{"model": scope.Model, "protocol": scope.Protocol, "key": keyInfo(scope), "candidates": list}
	}, func(_ Entry, v map[string]any) bool {
		raw, ok := v["order"].([]any)
		if !ok {
			return true
		}
		allowed := map[int64]bool{}
		for _, id := range ids {
			allowed[id] = true
		}
		var next []int64
		seen := map[int64]bool{}
		for _, x := range raw {
			n, ok := toInt(x)
			if !ok || !allowed[int64(n)] || seen[int64(n)] {
				continue
			}
			seen[int64(n)] = true
			next = append(next, int64(n))
		}
		if len(next) > 0 {
			ids = next
		}
		return true
	}, nil)
	return ids, halt
}

// UpstreamRequestInput 是 upstream_request 钩子的输入。
type UpstreamRequestInput struct {
	Scope    Scope
	Upstream UpstreamInfo
	// Attempt 是换上游的次数(从 1 开始);Retries 是插件要求重新生成的次数,两者互不影响
	Attempt int
	Retries int
	Body    []byte
	Headers map[string]string
}

// UpstreamRequestOutput 是对发往上游的请求的改写。Headers 里值为空字符串表示删除该头。
type UpstreamRequestOutput struct {
	Body    []byte
	Headers map[string]string
}

// 插件不允许改动的请求头:鉴权由网关自己写入。
var protectedHeaders = map[string]bool{
	"authorization": true, "x-api-key": true, "x-goog-api-key": true, "host": true, "content-length": true,
}

// UpstreamRequest 在每次发往上游前调用,插件可以改请求体和请求头(不含鉴权头)。
func (m *Manager) UpstreamRequest(ctx context.Context, in UpstreamRequestInput) (UpstreamRequestOutput, *Halt) {
	out := UpstreamRequestOutput{Body: in.Body, Headers: map[string]string{}}
	halt := m.run(ctx, HookUpstreamRequest, &in.Scope, false, func() map[string]any {
		var cur any
		_ = json.Unmarshal(out.Body, &cur)
		hdr := map[string]any{}
		for k, v := range in.Headers {
			hdr[k] = v
		}
		for k, v := range out.Headers {
			hdr[k] = v
		}
		return map[string]any{
			"protocol": in.Scope.Protocol, "model": in.Scope.Model, "attempt": in.Attempt, "retries": in.Retries, "body": cur, "headers": hdr, "key": keyInfo(in.Scope),
			"upstream": map[string]any{"id": in.Upstream.ID, "name": in.Upstream.Name, "multiplier": in.Upstream.Multiplier},
		}
	}, func(_ Entry, v map[string]any) bool {
		if b, ok := v["body"]; ok && b != nil {
			if raw, err := json.Marshal(b); err == nil && len(raw) <= maxResultSize {
				out.Body = raw
			}
		}
		if h, ok := v["headers"].(map[string]any); ok {
			for k, x := range h {
				if protectedHeaders[strings.ToLower(k)] {
					continue
				}
				out.Headers[k] = fmt.Sprint(x)
			}
		}
		return true
	}, nil)
	return out, halt
}

// UpstreamErrorInput 是 upstream_error 钩子的输入。
type UpstreamErrorInput struct {
	Scope    Scope
	Upstream UpstreamInfo
	Attempt  int
	Status   int // 0 表示网络错误
	Error    string
	Body     string
}

// Failover 的取值:插件对一次上游失败的处理决定。
type Failover int

const (
	FailoverDefault Failover = iota // 按网关默认规则
	FailoverRetry                   // 换下一个上游
	FailoverStop                    // 不再重试,直接把错误返回给客户端
)

// UpstreamError 在上游返回错误状态码或网络失败时调用。
// 插件返回 { retry: true|false } 决定是否换上游;不返回则按默认规则。
func (m *Manager) UpstreamError(ctx context.Context, in UpstreamErrorInput) Failover {
	decision := FailoverDefault
	m.run(ctx, HookUpstreamError, &in.Scope, false, func() map[string]any {
		return map[string]any{
			"model": in.Scope.Model, "attempt": in.Attempt, "status": in.Status, "error": in.Error, "body": in.Body, "key": keyInfo(in.Scope),
			"upstream": map[string]any{"id": in.Upstream.ID, "name": in.Upstream.Name},
		}
	}, func(_ Entry, v map[string]any) bool {
		if r, ok := v["retry"].(bool); ok {
			if r {
				decision = FailoverRetry
			} else {
				decision = FailoverStop
			}
		}
		return true
	}, nil)
	return decision
}

// ResponseInput 是 response 钩子的输入。
type ResponseInput struct {
	Scope    Scope
	Status   int
	Upstream UpstreamInfo
	Body     []byte
}

// Response 在非流式响应发回客户端前调用,插件可以改写响应体。
func (m *Manager) Response(ctx context.Context, in ResponseInput) ([]byte, *Halt) {
	out := in.Body
	halt := m.run(ctx, HookResponse, &in.Scope, false, func() map[string]any {
		var cur any
		_ = json.Unmarshal(out, &cur)
		return map[string]any{
			"protocol": in.Scope.Protocol, "model": in.Scope.Model, "status": in.Status, "body": cur, "key": keyInfo(in.Scope),
			"upstream": map[string]any{"id": in.Upstream.ID, "name": in.Upstream.Name, "multiplier": in.Upstream.Multiplier},
		}
	}, func(_ Entry, v map[string]any) bool {
		if b, ok := v["body"]; ok && b != nil {
			if raw, err := json.Marshal(b); err == nil && len(raw) <= maxResultSize {
				out = raw
			}
		}
		return true
	}, nil)
	return out, halt
}

// CompletionInput 是 completion 钩子的输入。
type CompletionInput struct {
	Scope      Scope
	Completion Completion
	// Rewritable 为 true 时(非流式)插件返回的 text 会替换回复文本;流式回复已经发出,只能观察
	Rewritable bool
	// CanRetry 为 true 时插件返回的 retry 会被采纳;流式回复已经发出,不能重发,要用 prefix 钩子
	CanRetry bool
	// Retries 是这个请求已经重新生成过的次数
	Retries int
}

// CompletionOutput 是 completion 钩子的结果:替换后的文本,或重新生成的声明。有 Retry 时 Text 无效。
type CompletionOutput struct {
	Text  *string
	Retry *Retry
}

// Completion 在一次回复结束后调用。
func (m *Manager) Completion(ctx context.Context, in CompletionInput) (out CompletionOutput) {
	m.run(ctx, HookCompletion, &in.Scope, false, func() map[string]any {
		cur := in.Completion
		if out.Text != nil {
			cur.Text = *out.Text
		}
		return map[string]any{
			"protocol": in.Scope.Protocol, "model": in.Scope.Model, "key": keyInfo(in.Scope),
			"text": cur.Text, "thinking": cur.Thinking, "toolCalls": cur.Calls, "finishReason": cur.FinishReason, "stream": !in.Rewritable,
			"retries": in.Retries,
		}
	}, func(e Entry, v map[string]any) bool {
		r, err := parseRetry(v)
		if err != nil {
			m.noteError(e, HookCompletion, err.Error())
		} else if r != nil && in.CanRetry {
			out.Retry, out.Text = r, nil
			return false
		}
		if s, ok := v["text"].(string); ok && in.Rewritable {
			out.Text = &s
		}
		return true
	}, nil)
	return out
}

// PrefixInput 是 prefix 钩子的输入:流式回复开头缓冲下来的内容。
type PrefixInput struct {
	Scope    Scope
	Text     string
	Thinking string
	// Trigger 是判定点的原因,取值见 Trigger* 常量
	Trigger string
	Retries int
}

// Prefix 在流式回复写出第一个事件之前调用,插件看到回复的开头,返回 retry 表示丢弃它并重新生成。
// 没有插件要求重试时返回 nil。
func (m *Manager) Prefix(ctx context.Context, in PrefixInput) (retry *Retry) {
	m.run(ctx, HookPrefix, &in.Scope, false, func() map[string]any {
		return map[string]any{
			"protocol": in.Scope.Protocol, "model": in.Scope.Model, "key": keyInfo(in.Scope),
			"text": in.Text, "thinking": in.Thinking, "trigger": in.Trigger, "retries": in.Retries,
		}
	}, func(e Entry, v map[string]any) bool {
		r, err := parseRetry(v)
		if err != nil {
			m.noteError(e, HookPrefix, err.Error())
			return true
		}
		if r != nil {
			retry = r
			return false
		}
		return true
	}, nil)
	return retry
}

// ChunkInput 是 stream_chunk 钩子的输入:一个已按客户端协议转换好的 SSE 事件。
type ChunkInput struct {
	Scope Scope
	Index int
	Event string // SSE 的 event: 行,没有则为空
	Data  string // SSE 的 data: 内容
}

// StreamChunk 对每个发往客户端的 SSE 事件调用。插件返回 { data } 改写内容,{ drop: true } 丢弃该事件。
func (m *Manager) StreamChunk(ctx context.Context, in ChunkInput) (event, data string, keep bool) {
	event, data, keep = in.Event, in.Data, true
	m.run(ctx, HookStreamChunk, &in.Scope, false, func() map[string]any {
		return map[string]any{"protocol": in.Scope.Protocol, "model": in.Scope.Model, "index": in.Index, "event": event, "data": data}
	}, func(_ Entry, v map[string]any) bool {
		if d, _ := v["drop"].(bool); d {
			keep = false
			return false
		}
		if s, ok := v["data"].(string); ok {
			data = s
		}
		if s, ok := v["event"].(string); ok {
			event = s
		}
		return true
	}, nil)
	return event, data, keep
}

// DeltaInput 是 delta 钩子的输入:一个归一化的增量。
type DeltaInput struct {
	Scope Scope
	Index int
	Kind  string // text | thinking | tool_call
	Text  string
}

// Delta 对每个归一化增量调用。插件对文本增量返回 { text } 改写、{ drop: true } 丢弃;思考和工具调用增量只读。
func (m *Manager) Delta(ctx context.Context, in DeltaInput) (text string, keep bool) {
	text, keep = in.Text, true
	m.run(ctx, HookDelta, &in.Scope, false, func() map[string]any {
		return map[string]any{"protocol": in.Scope.Protocol, "model": in.Scope.Model, "index": in.Index, "kind": in.Kind, "text": text}
	}, func(_ Entry, v map[string]any) bool {
		if in.Kind != DeltaText {
			return true
		}
		if d, _ := v["drop"].(bool); d {
			keep = false
			return false
		}
		if s, ok := v["text"].(string); ok {
			text = s
		}
		return true
	}, nil)
	return text, keep
}

// CallTool 执行模型对注入工具的一次调用,由提供该工具的插件处理。
func (m *Manager) CallTool(ctx context.Context, scope Scope, pluginID int64, call Call) ToolResult {
	res := ToolResult{Call: call}
	for _, e := range m.reg.Active(HookTool, &scope) {
		if e.ID != pluginID {
			continue
		}
		r := e.Program.Call(HookTool, map[string]any{
			"name": call.Name, "args": call.Args, "callId": call.ID, "model": scope.Model, "protocol": scope.Protocol,
			"key": keyInfo(scope), "config": e.Config,
		})
		m.note(e, HookTool, r)
		switch {
		case r.Err != nil:
			res.IsError, res.Content = true, r.Err.Error()
		case r.Value == nil:
			res.IsError, res.Content = true, "插件的 tool 钩子没有返回结果"
		case r.Value["error"] != nil:
			res.IsError, res.Content = true, argString(r.Value["error"])
		default:
			res.Content = argString(r.Value["result"])
		}
		if tr := traceFrom(ctx); tr != nil {
			tr.steps = append(tr.steps, TraceStep{PluginID: e.ID, Plugin: e.Name, Hook: HookTool, TookMS: float64(r.Took.Microseconds()) / 1000, Logs: r.Logs, Output: r.Value})
		}
		return res
	}
	res.IsError, res.Content = true, "提供这个工具的插件不可用"
	return res
}

// UsageInput 是 usage 钩子的输入。
type UsageInput struct {
	Scope        Scope
	Status       int
	Upstream     UpstreamInfo
	Input        int64
	Output       int64
	CacheRead    int64
	CacheWrite   int64
	StandardCost float64
	LatencyMS    int64
	// Retries 是这个请求被插件要求重新生成的次数;Input 和 Output 已经包含这些轮次的用量
	Retries int
}

// UsageOutput 是 usage 钩子调整后的用量。
type UsageOutput struct {
	Input, Output, CacheRead, CacheWrite int64
}

func usageInput(in UsageInput, cur UsageOutput) map[string]any {
	return map[string]any{
		"key": keyInfo(in.Scope), "model": in.Scope.Model, "protocol": in.Scope.Protocol, "status": in.Status,
		"upstream":    map[string]any{"id": in.Upstream.ID, "name": in.Upstream.Name, "multiplier": in.Upstream.Multiplier},
		"inputTokens": cur.Input, "outputTokens": cur.Output, "cacheRead": cur.CacheRead, "cacheWrite": cur.CacheWrite,
		"standardCost": in.StandardCost, "latencyMs": in.LatencyMS, "retries": in.Retries,
	}
}

// Usage 在用量算出后、写库前调用。插件可以调整 token 数(不会为负)。
func (m *Manager) Usage(ctx context.Context, in UsageInput) UsageOutput {
	out := UsageOutput{Input: in.Input, Output: in.Output, CacheRead: in.CacheRead, CacheWrite: in.CacheWrite}
	m.run(ctx, HookUsage, &in.Scope, false, func() map[string]any { return usageInput(in, out) }, func(_ Entry, v map[string]any) bool {
		set := func(key string, dst *int64) {
			if f, ok := toFloat(v[key]); ok && f >= 0 {
				*dst = int64(f)
			}
		}
		set("inputTokens", &out.Input)
		set("outputTokens", &out.Output)
		set("cacheRead", &out.CacheRead)
		set("cacheWrite", &out.CacheWrite)
		return true
	}, nil)
	return out
}

// Finish 在请求完全结束后异步调用,返回值被忽略。适合写日志、向外部服务发通知。
func (m *Manager) Finish(in UsageInput) {
	if !m.HasFor(HookFinish, in.Scope) {
		return
	}
	go m.run(context.Background(), HookFinish, &in.Scope, false, func() map[string]any {
		return usageInput(in, UsageOutput{Input: in.Input, Output: in.Output, CacheRead: in.CacheRead, CacheWrite: in.CacheWrite})
	}, func(Entry, map[string]any) bool { return true }, nil)
}

// Models 在响应 /v1/models 时调用。插件返回 { models: [id...] } 替换列表。
func (m *Manager) Models(ctx context.Context, scope Scope, models []string) []string {
	cur := models
	m.run(ctx, HookModels, &scope, false, func() map[string]any {
		return map[string]any{"models": cur, "key": keyInfo(scope)}
	}, func(_ Entry, v map[string]any) bool {
		if raw, ok := v["models"].([]any); ok {
			next := make([]string, 0, len(raw))
			for _, x := range raw {
				if s, ok := x.(string); ok && s != "" {
					next = append(next, s)
				}
			}
			cur = next
		}
		return true
	}, nil)
	return cur
}

// Emit 把系统事件异步交给定义了 event 钩子的插件。
func (m *Manager) Emit(event string, data map[string]any) {
	if !m.Has(HookEvent) {
		return
	}
	go m.run(context.Background(), HookEvent, nil, false, func() map[string]any {
		return map[string]any{"type": event, "data": data, "at": time.Now().Format(time.RFC3339)}
	}, func(Entry, map[string]any) bool { return true }, nil)
}

// ---- 试运行 -----------------------------------------------------------------

// DryRunResult 是试运行的结果:逐步的执行记录和最终的请求。
type DryRunResult struct {
	Steps    []TraceStep      `json:"steps"`
	Model    string           `json:"model"`
	Body     json.RawMessage  `json:"body"`
	Halt     *DryRunHalt      `json:"halt"`
	Injected map[string]int64 `json:"injected_tools"`
	// Output 是回复样本经过 prefix、completion 钩子的结果;没有跑这两个钩子时为 nil
	Output *DryRunOutput `json:"output"`
}

// Sample 是试运行输出类钩子用的回复样本。
type Sample struct {
	Text    string `json:"text"`
	Stream  bool   `json:"stream"`
	Retries int    `json:"retries"`
}

// DryRunOutput 说明样本回复被钩子怎样处理:改写后的文本、是否要求重新生成,以及重发时的请求体。
type DryRunOutput struct {
	// Window 与 Trigger 是 prefix 钩子看到的开头和判定原因,只在流式样本上有值
	Window  string `json:"window,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	// Text 是 completion 钩子改写后的回复文本,流式样本上钩子只能观察,文本不变
	Text string `json:"text"`
	// Retry 非 nil 表示网关会丢弃这次回复并重发
	Retry *Retry `json:"retry"`
	// Resend 是重发时发给上游的请求体(客户端协议),已经拼上 Retry 里的提示
	Resend json.RawMessage `json:"resend_body,omitempty"`
}

// DryRunHalt 说明请求在试运行中被终止的方式。
type DryRunHalt struct {
	Kind    string `json:"kind"` // reject | respond
	Status  int    `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
	Text    string `json:"text,omitempty"`
}

// DryRun 用给定的请求体按顺序跑 hooks 里的钩子,不访问上游。
// 输入类钩子(request、prompt)处理请求体;输出类钩子(prefix、completion)处理 sample 里的回复样本,
// 是否重新生成、重发时的请求体都在 Output 里。hooks 为空时只跑 request 和 prompt。
func (m *Manager) DryRun(ctx context.Context, scope Scope, stream bool, body []byte, hooks []Hook, sample *Sample) *DryRunResult {
	tr := &trace{}
	ctx = context.WithValue(ctx, traceKey, tr)
	res := &DryRunResult{Model: scope.Model, Injected: map[string]int64{}}
	if len(hooks) == 0 {
		hooks = []Hook{HookRequest, HookPrompt}
	}
	want := map[Hook]bool{}
	for _, h := range hooks {
		want[h] = true
	}
	finish := func(halt *Halt, final []byte) *DryRunResult {
		res.Steps = tr.steps
		res.Body = final
		if halt != nil {
			res.Halt = &DryRunHalt{Kind: "reject", Status: halt.Status, Message: halt.Message}
			if halt.Respond != nil {
				res.Halt = &DryRunHalt{Kind: "respond", Text: halt.Respond.Text, Status: halt.Respond.Status}
			}
		}
		return res
	}
	cur := body
	if want[HookRequest] {
		rq, halt := m.Request(ctx, scope, stream, cur)
		res.Model = rq.Model
		if halt != nil {
			return finish(halt, rq.Body)
		}
		scope.Model, cur = rq.Model, rq.Body
	}
	if want[HookPrompt] {
		pr, halt := m.Prompt(ctx, scope, stream, cur)
		res.Injected = pr.Injected
		if halt != nil {
			return finish(halt, pr.Body)
		}
		cur = pr.Body
	}
	if sample != nil && (want[HookPrefix] || want[HookCompletion]) {
		res.Output = m.dryRunOutput(ctx, scope, cur, want, *sample)
	}
	return finish(nil, cur)
}

// dryRunOutput 把回复样本交给 prefix(流式)和 completion 钩子,模拟网关的处理。
func (m *Manager) dryRunOutput(ctx context.Context, scope Scope, body []byte, want map[Hook]bool, s Sample) *DryRunOutput {
	comp := Completion{Text: s.Text, FinishReason: "stop"}
	out := &DryRunOutput{Text: s.Text}
	if s.Stream {
		if want[HookPrefix] {
			out.Window, out.Trigger = PrefixWindow(comp)
			out.Retry = m.Prefix(ctx, PrefixInput{Scope: scope, Text: out.Window, Trigger: out.Trigger, Retries: s.Retries})
		}
		if want[HookCompletion] && out.Retry == nil {
			m.Completion(ctx, CompletionInput{Scope: scope, Completion: comp, Retries: s.Retries})
		}
	} else if want[HookCompletion] {
		c := m.Completion(ctx, CompletionInput{Scope: scope, Completion: comp, Rewritable: true, CanRetry: true, Retries: s.Retries})
		out.Retry = c.Retry
		if c.Text != nil {
			out.Text = *c.Text
		}
	}
	if out.Retry != nil {
		if next, err := ApplyRetry(scope.Protocol, body, *out.Retry); err == nil {
			out.Resend = next
		}
	}
	return out
}

// Isolated 返回一个只含这一个插件的临时管理器,用于试运行还没保存或没启用的插件。
// 它的键值存储只在内存里,不会改动真实数据。
func (m *Manager) Isolated(source string, id int64, name string, config json.RawMessage, match store.PluginMatch) (*Manager, error) {
	prog, err := Compile(source)
	if err != nil {
		return nil, err
	}
	kv := newKV(m.st, id, nil)
	prog.Bind(kv)
	tmp := &Manager{st: m.st, reg: NewRegistry(), kvs: map[int64]*KV{id: kv}, stats: map[int64]map[Hook]*hookStat{}, lastTick: map[int64]time.Time{}}
	tmp.reg.Set([]Entry{{ID: id, Name: name, Program: prog, Match: matchFrom(match), Config: mergeConfig(prog.Meta().Config, config), KV: kv}}, nil)
	return tmp, nil
}
