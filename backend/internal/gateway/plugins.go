package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/plugin"
	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/upstream"
	"github.com/lumenapi/lumenapi/internal/usage"
)

const (
	maxToolRounds = 5
	toolBudget    = 3 * time.Minute
)

// formatSSE 把一个事件写成 SSE 文本。
func formatSSE(ev sseEvent) string {
	var sb strings.Builder
	if ev.Event != "" {
		sb.WriteString("event: " + ev.Event + "\n")
	}
	if ev.Data != "" || ev.Event == "" {
		for _, line := range strings.Split(ev.Data, "\n") {
			sb.WriteString("data: " + line + "\n")
		}
	}
	sb.WriteString("\n")
	return sb.String()
}

// stop 输出插件的决定:拒绝,或不访问上游直接作答。
func (g *Gateway) stop(c *gin.Context, cl caller, req request, h *plugin.Halt) {
	if h.Respond == nil {
		deny(c, h.Status, h.Message)
		return
	}
	r := h.Respond
	status := http.StatusOK
	switch {
	case r.Raw:
		status = r.Status
		b, _ := json.Marshal(r.Body)
		c.Data(status, "application/json", b)
	case req.stream:
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(c.Writer, plugin.BuildStream(req.protocol, req.model, plugin.Completion{Text: r.Text, FinishReason: r.FinishReason}, plugin.Tokens{}))
	default:
		c.Data(http.StatusOK, "application/json", plugin.BuildResponse(req.protocol, req.model, plugin.Completion{Text: r.Text, FinishReason: r.FinishReason}, plugin.Tokens{}))
	}
	// 没有访问上游,用量记 0 并且不关联上游
	_ = g.st.AddUsage(context.Background(), store.UsageLog{
		UserID: cl.user.ID, KeyID: cl.keyID, Model: req.model, Protocol: req.protocol, Multiplier: 1, Status: status,
	})
	g.plugins.Finish(plugin.UsageInput{Scope: req.scope, Status: status})
}

// maxRetries 是插件可以要求重新生成的次数上限。
const maxRetries = 2

// maxGateBytes 是流式回复开头最多缓冲的字节数。思考内容也会被缓冲,超过这个量就提前判定,避免无限等待。
const maxGateBytes = 1 << 20

// regen 是 relay 放弃一次回复、要求重新生成时的返回:插件的声明、拼好提示的请求体,以及这次回复已经消耗的用量。
type regen struct {
	retry *plugin.Retry
	body  []byte
	used  usage.Tokens
}

// withCarry 把之前被丢弃的回复的用量加到 t 上。
func (r request) withCarry(t usage.Tokens) usage.Tokens {
	return usage.Tokens{Input: t.Input + r.carry.Input, Output: t.Output + r.carry.Output, CacheRead: t.CacheRead + r.carry.CacheRead, CacheWrite: t.CacheWrite + r.carry.CacheWrite}
}

// elapsed 是请求的耗时。重新生成过时从第一次尝试算起,包含被丢弃的那些轮。
func (r request) elapsed(started, end time.Time) time.Duration {
	if r.retries > 0 && !r.began.IsZero() {
		return end.Sub(r.began)
	}
	return end.Sub(started)
}

// regenerated 返回用 rg 的请求体重发的请求:次数加一,被丢弃回复的用量并入 carry。
func (r request) regenerated(rg *regen) request {
	r.body, r.retries = rg.body, r.retries+1
	r.carry = r.withCarry(rg.used)
	return r
}

// outPipe 把插件的输出类钩子(response、prefix、completion、stream_chunk、delta)串在响应路径上。
type outPipe struct {
	g    *Gateway
	req  request
	info plugin.UpstreamInfo
	// base 是重新生成时要拼上提示的请求体(客户端协议)
	base []byte

	response, prefix, completion, chunk, delta bool
	idx                                        int
	text, thinking                             strings.Builder
}

func (g *Gateway) pipe(req request, u *store.Upstream, status int) *outPipe {
	p := &outPipe{g: g, req: req, base: req.body, info: plugin.UpstreamInfo{ID: u.ID, Name: u.Label, Multiplier: upstream.Multiplier(u, time.Now().In(g.loc)), Tier: u.Tier}}
	if status >= 400 || req.raw {
		return p
	}
	has := func(h plugin.Hook) bool { return g.plugins.HasFor(h, req.scope) }
	p.response, p.completion, p.chunk, p.delta = has(plugin.HookResponse), has(plugin.HookCompletion), has(plugin.HookStreamChunk), has(plugin.HookDelta)
	// prefix 只用来决定是否重新生成,次数用完后不再缓冲
	p.prefix = req.stream && p.canRetry() && has(plugin.HookPrefix)
	return p
}

func (p *outPipe) canRetry() bool { return p.req.retries < maxRetries }

// wantsBody 报告非流式响应是否需要缓冲后交给插件。
func (p *outPipe) wantsBody() bool { return p.response || p.completion }

// wantsEvents 报告流式响应是否需要逐个事件交给插件。
func (p *outPipe) wantsEvents() bool { return p.chunk || p.delta || p.completion || p.prefix }

// redo 把插件的重试声明落到请求体上。提示写不进去时放弃重试,回复照常发出。
func (p *outPipe) redo(r *plugin.Retry) *regen {
	body, err := plugin.ApplyRetry(p.req.protocol, p.base, *r)
	if err != nil {
		log.Printf("插件要求重新生成(%s),但提示无法写入请求,回复照常发出:%v", r.Reason, err)
		return nil
	}
	return &regen{retry: r, body: body}
}

// checkPrefix 把回复的开头交给 prefix 钩子,返回非 nil 表示要丢弃这次回复重新生成。
func (p *outPipe) checkPrefix(ctx context.Context, text, thinking, trigger string) *regen {
	r := p.g.plugins.Prefix(ctx, plugin.PrefixInput{Scope: p.req.scope, Text: text, Thinking: thinking, Trigger: trigger, Retries: p.req.retries})
	if r == nil {
		return nil
	}
	return p.redo(r)
}

// body 处理一份完整的非流式响应(客户端协议)。返回非 nil 的 regen 表示丢弃这份回复重新生成。
func (p *outPipe) body(ctx context.Context, raw []byte) ([]byte, *plugin.Halt, *regen) {
	out := raw
	if p.response {
		var halt *plugin.Halt
		if out, halt = p.g.plugins.Response(ctx, plugin.ResponseInput{Scope: p.req.scope, Status: http.StatusOK, Upstream: p.info, Body: out}); halt != nil {
			return nil, halt, nil
		}
	}
	if p.completion {
		if c, err := plugin.ReadCompletion(p.req.protocol, out); err == nil {
			res := p.g.plugins.Completion(ctx, plugin.CompletionInput{Scope: p.req.scope, Completion: c, Rewritable: true, CanRetry: p.canRetry(), Retries: p.req.retries})
			if res.Retry != nil {
				if rg := p.redo(res.Retry); rg != nil {
					return nil, nil, rg
				}
			} else if res.Text != nil && *res.Text != c.Text {
				if next, err := plugin.ReplaceText(p.req.protocol, out, *res.Text); err == nil {
					out = next
				}
			}
		}
	}
	return out, nil, nil
}

// event 处理一个流式事件(客户端协议),keep 为 false 表示丢弃。
func (p *outPipe) event(ctx context.Context, ev sseEvent) (sseEvent, bool) {
	if ev.Data == "[DONE]" {
		return ev, true
	}
	p.idx++
	if p.chunk {
		e, d, keep := p.g.plugins.StreamChunk(ctx, plugin.ChunkInput{Scope: p.req.scope, Index: p.idx, Event: ev.Event, Data: ev.Data})
		if !keep {
			return ev, false
		}
		ev.Event, ev.Data = e, d
	}
	if p.delta || p.completion {
		if kind, text, ok := plugin.ReadDelta(p.req.protocol, ev.Data); ok {
			if p.delta {
				nt, keep := p.g.plugins.Delta(ctx, plugin.DeltaInput{Scope: p.req.scope, Index: p.idx, Kind: kind, Text: text})
				if !keep {
					return ev, false
				}
				if kind == plugin.DeltaText && nt != text {
					ev.Data = plugin.ReplaceDelta(p.req.protocol, ev.Data, nt)
					text = nt
				}
			}
			switch kind {
			case plugin.DeltaText:
				p.text.WriteString(text)
			case plugin.DeltaThinking:
				p.thinking.WriteString(text)
			}
		}
	}
	return ev, true
}

// done 在流结束后把累积的回复交给 completion 钩子,流式回复已经发出,只能观察。
func (p *outPipe) done(ctx context.Context) {
	if !p.completion {
		return
	}
	p.g.plugins.Completion(ctx, plugin.CompletionInput{
		Scope: p.req.scope, Completion: plugin.Completion{Text: p.text.String(), Thinking: p.thinking.String()}, Retries: p.req.retries,
	})
}

// gate 缓冲流式回复的开头:在写出任何事件之前把开头交给 prefix 钩子,
// 放行就把缓冲连同后续事件一起输出,要求重新生成就整体丢弃,客户端什么也没看到。
// 判定点:缓冲到 plugin.PrefixChars 个字、出现工具调用、出现结束标记、流提前结束,以及缓冲超过 maxGateBytes。
type gate struct {
	p              *outPipe
	held           []sseEvent
	size, runes    int
	text, thinking strings.Builder
	open           bool
}

// gate 返回这个响应的开头缓冲;没有 prefix 钩子要处理时返回 nil。
func (p *outPipe) gate() *gate {
	if !p.prefix {
		return nil
	}
	return &gate{p: p}
}

// feed 收下一个事件,返回现在可以写出的事件。regen 非 nil 表示这次回复被丢弃,要重新生成。
func (g *gate) feed(ctx context.Context, ev sseEvent) ([]sseEvent, *regen) {
	if g.open {
		return []sseEvent{ev}, nil
	}
	g.held = append(g.held, ev)
	g.size += len(ev.Event) + len(ev.Data)
	trigger := ""
	if ev.Data != "[DONE]" {
		if kind, text, ok := plugin.ReadDelta(g.p.req.protocol, ev.Data); ok {
			switch kind {
			case plugin.DeltaText:
				g.text.WriteString(text)
				g.runes += utf8.RuneCountInString(text)
			case plugin.DeltaThinking:
				g.thinking.WriteString(text)
			case plugin.DeltaToolCall:
				trigger = plugin.TriggerToolCall
			}
		}
		switch {
		case trigger != "":
		case g.runes >= plugin.PrefixChars:
			trigger = plugin.TriggerLength
		case plugin.IsFinish(g.p.req.protocol, ev.Data):
			trigger = plugin.TriggerFinish
		}
	}
	if trigger == "" && g.size > maxGateBytes {
		trigger = plugin.TriggerLength
	}
	if trigger == "" {
		return nil, nil
	}
	return g.decide(ctx, trigger)
}

// end 在流结束时判定还没判定过的回复。
func (g *gate) end(ctx context.Context) ([]sseEvent, *regen) {
	if g.open || len(g.held) == 0 {
		g.open = true
		return nil, nil
	}
	return g.decide(ctx, plugin.TriggerEnd)
}

// flush 放行缓冲的全部事件,不再询问插件。上游流中断时用,已经收到的内容照常给客户端。
func (g *gate) flush() []sseEvent {
	held := g.held
	g.held, g.open = nil, true
	return held
}

func (g *gate) decide(ctx context.Context, trigger string) ([]sseEvent, *regen) {
	held := g.flush()
	if rg := g.p.checkPrefix(ctx, g.text.String(), g.thinking.String(), trigger); rg != nil {
		return nil, rg
	}
	return held, nil
}

// runTools 处理插件注入了工具的请求:模型调用这些工具时由网关交给插件执行,把结果喂回模型再请求一轮,
// 直到模型不再调用注入的工具。中间轮次全部以非流式向上游请求;客户端要求流式时,最终回复生成为一次性发出的流。
// 同一轮里属于客户端自己工具的调用会被丢弃,由模型在拿到结果后重新发起。
func (g *Gateway) runTools(c *gin.Context, cl caller, req request, candidates []*store.Upstream, injected map[string]int64) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), toolBudget)
	defer cancel()
	started := time.Now()
	body := req.body
	var total usage.Tokens
	var last *store.Upstream
	// final 是模型最终的回复(客户端协议);out 是它经过 response、completion 钩子后的非流式响应
	var final, out []byte
	var pipe *outPipe

	fail := func(status int, msg string) {
		writeError(c, req.protocol, status, msg)
		if last != nil {
			g.record(cl, req, last, status, total, time.Since(started), perf{})
		}
	}

	for round := 0; ; round++ {
		rr := req
		rr.internal, rr.stream = true, false
		var err error
		if rr.body, err = plugin.DisableStream(req.protocol, body); err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		if req.protocol == protoGemini {
			rr.path = strings.Replace(rr.path, ":streamGenerateContent", ":generateContent", 1)
		}
		if rr.plan, err = choosePlan(req.protocol, req.model, false); err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		if err := rr.prepare(); err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		res, lastStatus, halt := g.dispatch(ctx, c.Request, rr, candidates)
		if halt != nil {
			fail(halt.Status, halt.Message)
			return
		}
		if res == nil {
			if c.Request.Context().Err() != nil {
				return
			}
			msg := "上游请求失败"
			if lastStatus != 0 {
				msg += "(最后一次状态码 " + http.StatusText(lastStatus) + ")"
			}
			fail(http.StatusBadGateway, msg)
			return
		}
		last = res.u
		req.scope.GroupID = last.ID
		raw, err := io.ReadAll(io.LimitReader(res.resp.Body, maxRequestBody))
		_ = res.resp.Body.Close()
		if err != nil {
			if clientGone(c) { // 客户端自己走了:前面几轮的用量照常记,不算上游的错
				g.record(cl, req, res.u, statusClientClosed, total, time.Since(started), perf{})
				return
			}
			g.sched.MarkFailed(res.u.ID)
			g.passive(res.u, false, time.Since(res.started), perf{})
			fail(http.StatusBadGateway, "读取上游响应失败")
			return
		}
		if res.resp.StatusCode >= 400 {
			g.passive(res.u, true, time.Since(res.started), perf{})
			fail(res.resp.StatusCode, upstreamMessage(raw))
			return
		}
		sn := usage.NewSniffer(false)
		_, _ = sn.Write(raw)
		t := sn.Finish()
		total.Input, total.Output, total.CacheRead, total.CacheWrite = total.Input+t.Input, total.Output+t.Output, total.CacheRead+t.CacheRead, total.CacheWrite+t.CacheWrite

		clientBody := raw
		if rr.plan.tc != nil {
			if clientBody, err = rr.plan.tc.Response(raw); err != nil {
				fail(http.StatusBadGateway, err.Error())
				return
			}
		}
		comp, err := plugin.ReadCompletion(req.protocol, clientBody)
		if err != nil {
			fail(http.StatusBadGateway, err.Error())
			return
		}
		var calls []plugin.Call
		for _, call := range comp.Calls {
			if _, ok := injected[call.Name]; ok {
				calls = append(calls, call)
			}
		}
		if len(calls) == 0 {
			// 最终回复:先让输出钩子判断要不要重新生成,重新生成沿用已经追加了工具轮次的请求体,不占用工具轮数
			final = clientBody
			pipe = g.pipe(req, last, http.StatusOK)
			pipe.base = body
			var rg *regen
			if !req.stream {
				var halt *plugin.Halt
				if out, halt, rg = pipe.body(ctx, final); halt != nil {
					fail(halt.Status, halt.Message)
					return
				}
			} else if pipe.prefix {
				comp, _ := plugin.ReadCompletion(req.protocol, final)
				text, trigger := plugin.PrefixWindow(comp)
				rg = pipe.checkPrefix(ctx, text, comp.Thinking, trigger)
			}
			if rg != nil {
				body, req.retries = rg.body, req.retries+1
				round--
				continue
			}
			break
		}
		if round >= maxToolRounds {
			fail(http.StatusBadGateway, "工具调用超过轮数上限")
			return
		}
		results := make([]plugin.ToolResult, len(calls))
		for i, call := range calls {
			results[i] = g.plugins.CallTool(ctx, req.scope, injected[call.Name], call)
		}
		if body, err = plugin.AppendToolRound(req.protocol, body, clientBody, results); err != nil {
			fail(http.StatusBadGateway, err.Error())
			return
		}
	}

	g.passive(last, true, time.Since(started), perf{})
	if !req.stream {
		c.Data(http.StatusOK, "application/json", out)
		g.record(cl, req, last, http.StatusOK, total, time.Since(started), perf{})
		return
	}
	comp, _ := plugin.ReadCompletion(req.protocol, final)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)
	for _, ev := range parseSSEText(plugin.BuildStream(req.protocol, req.model, comp, plugin.Tokens{Input: total.Input, Output: total.Output})) {
		if out, keep := pipe.event(ctx, ev); keep {
			_, _ = io.WriteString(c.Writer, formatSSE(out))
		}
	}
	c.Writer.Flush()
	pipe.done(ctx)
	g.record(cl, req, last, http.StatusOK, total, time.Since(started), perf{})
}
