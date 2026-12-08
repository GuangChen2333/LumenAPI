package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/plugin"
	"github.com/lumenapi/lumenapi/internal/scheduler"
	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/upstream"
	"github.com/lumenapi/lumenapi/internal/usage"
)

const (
	maxRequestBody = 32 << 20
	maxAttempts    = 4
)

// Gateway 把客户端请求按优先级转发给上游,并记录用量。
// 客户端协议与上游原生协议一致时原样透传,不一致时经协议转换。
type Gateway struct {
	st      *store.Store
	sched   *scheduler.Scheduler
	plugins *plugin.Manager
	loc     *time.Location
	http    *http.Client
	// slow 用于图片、视频这类等待响应头可能很久的请求
	slow *http.Client
	aff  *affinity
}

func New(st *store.Store, sched *scheduler.Scheduler, plugins *plugin.Manager, loc *time.Location) *Gateway {
	client := func(headerTimeout time.Duration) *http.Client {
		// 流式响应可能持续很久,只限制等待响应头的时间
		return &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: headerTimeout,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       90 * time.Second,
		}}
	}
	return &Gateway{
		st: st, sched: sched, plugins: plugins, loc: loc,
		http: client(90 * time.Second), slow: client(10 * time.Minute), aff: newAffinity(),
	}
}

func (g *Gateway) Register(r *gin.Engine) {
	auth := r.Group("", g.authenticate)
	auth.GET("/v1/models", g.models)
	auth.GET("/v1/models/*model", g.model)
	auth.POST("/v1/chat/completions", g.proxy(protoChat))
	auth.POST("/v1/responses", g.proxy(protoResponses))
	auth.POST("/v1/messages", g.proxy(protoAnthropic))
	auth.POST("/v1/messages/count_tokens", g.countTokens)
	auth.GET("/v1beta/models", g.geminiModels)
	auth.GET("/v1beta/models/*name", g.geminiModels)
	auth.POST("/v1beta/models/*action", g.gemini)
	g.registerPassthrough(auth)
}

type caller struct {
	user    *store.User
	keyID   int64
	keyName string
	// routes 是密钥自己选的上游顺序,为空时按全局优先级
	routes []int64
}

func (g *Gateway) authenticate(c *gin.Context) {
	key := clientKey(c.Request)
	if key == "" {
		deny(c, http.StatusUnauthorized, "缺少 API 密钥")
		return
	}
	info, err := g.st.KeyOwner(c.Request.Context(), key)
	if err != nil {
		deny(c, http.StatusUnauthorized, "API 密钥无效或已停用")
		return
	}
	c.Set("caller", caller{user: info.User, keyID: info.KeyID, keyName: info.KeyName, routes: info.Routes})
	go g.st.TouchKey(context.Background(), info.KeyID)
}

func clientKey(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	for _, h := range []string{"x-api-key", "x-goog-api-key"} {
		if v := r.Header.Get(h); v != "" {
			return v
		}
	}
	return r.URL.Query().Get("key")
}

func deny(c *gin.Context, status int, msg string) {
	writeError(c, c.GetString("protocol"), status, msg)
	c.Abort()
}

// writeError 按客户端使用的协议输出错误,这样各家 SDK 都能解析。
func writeError(c *gin.Context, protocol string, status int, msg string) {
	switch protocol {
	case protoAnthropic:
		c.JSON(status, gin.H{"type": "error", "error": gin.H{"type": "api_error", "message": msg}})
	case protoGemini:
		c.JSON(status, gin.H{"error": gin.H{"code": status, "message": msg, "status": "UNAVAILABLE"}})
	default:
		c.JSON(status, gin.H{"error": gin.H{"message": msg, "type": "lumen_error"}})
	}
}

// request 是一次已解析的客户端请求。
type request struct {
	protocol string
	model    string
	stream   bool
	// body 是客户端协议的请求体,已经过插件处理
	body  []byte
	path  string
	query url.Values
	scope plugin.Scope
	plan  plan
	// upstreamBody 是发给上游的请求体,透传时与 body 相同
	upstreamBody []byte
	// internal 表示网关内部发起的非流式请求(工具调用的中间轮次),不沿用客户端的 Accept
	internal bool
	// retries 是插件要求重新生成的次数;carry 是被丢弃的那些回复已经消耗的用量;began 是第一次尝试的开始时间
	retries int
	carry   usage.Tokens
	began   time.Time

	// object 和 session 是会话粘性的键,见 affinity.go
	object, session string
	// 以下用于不经协议转换、原样转发的接口(嵌入、图片、音频、Responses 子路径等)
	raw          bool   // 原样转发:不跑内容类插件,请求体和响应体都不转换
	method       string // 为空表示 POST
	upstreamPath string // 为空表示按协议选路径
	slow         bool   // 响应头可能很久才到
	// probe 表示请求里没有模型,不知道该发给谁:依次试各个上游,404 也算该上游不认识这个对象
	probe bool
	// contentType 是原样转发的请求体的类型,改写 multipart 里的模型名时需要它的分隔符
	contentType string
}

func (g *Gateway) proxy(protocol string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set("protocol", protocol)
		cl := c.MustGet("caller").(caller)
		ctx := c.Request.Context()
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBody))
		if err != nil {
			deny(c, http.StatusRequestEntityTooLarge, "请求体过大或读取失败")
			return
		}
		req := request{protocol: protocol, body: body, path: c.Request.URL.Path, query: c.Request.URL.Query()}
		req.model, req.stream = parseRequest(protocol, c.Param("action"), body)
		if req.model == "" {
			deny(c, http.StatusBadRequest, "请求里没有指定模型")
			return
		}
		req.scope = plugin.Scope{KeyID: cl.keyID, KeyName: cl.keyName, Model: req.model, Protocol: protocol}
		req.object, req.session = affinityKeys(protocol, cl.keyID, req.model, c.Request.Header, body)

		if g.plugins.Has(plugin.HookAuth) {
			if halt := g.plugins.Auth(ctx, plugin.AuthInput{Scope: req.scope, Path: req.path, Method: c.Request.Method, IP: c.ClientIP(), Headers: safeHeaders(c.Request.Header)}); halt != nil {
				g.stop(c, cl, req, halt)
				return
			}
		}
		if g.plugins.HasFor(plugin.HookRequest, req.scope) {
			out, halt := g.plugins.Request(ctx, req.scope, req.stream, req.body)
			if halt != nil {
				g.stop(c, cl, req, halt)
				return
			}
			req.body = out.Body
			if out.Model != req.model {
				req.setModel(out.Model)
			}
		}
		req.plan, err = choosePlan(protocol, req.model, req.stream)
		if err != nil {
			deny(c, http.StatusBadRequest, err.Error())
			return
		}
		candidates, halt := g.pick(c, cl, req)
		if halt != nil {
			g.stop(c, cl, req, halt)
			return
		}
		// prompt 在候选上游和 route 排序确定之后、协议转换之前运行。这时已经知道首选的上游,
		// 所以能按分组限定;换上游重试时不会重跑,提示词按首选分组处理。
		var injected map[string]int64
		pscope := req.scope
		if len(candidates) > 0 {
			pscope.GroupID = candidates[0].ID
		}
		if g.plugins.HasFor(plugin.HookPrompt, pscope) {
			out, halt := g.plugins.Prompt(ctx, pscope, req.stream, req.body)
			if halt != nil {
				g.stop(c, cl, req, halt)
				return
			}
			req.body, injected = out.Body, out.Injected
		}
		if len(candidates) == 0 {
			deny(c, http.StatusServiceUnavailable, "没有可用的上游提供模型 "+req.model)
			return
		}
		if len(injected) > 0 {
			g.runTools(c, cl, req, candidates, injected)
			return
		}
		if err := req.prepare(); err != nil {
			deny(c, http.StatusBadRequest, err.Error())
			return
		}
		g.forward(c, cl, req, candidates)
	}
}

// prepare 按转换路径生成发给上游的请求体。
func (r *request) prepare() (err error) {
	r.upstreamBody = r.body
	if r.plan.tc != nil {
		r.upstreamBody, err = r.plan.tc.Request(r.body)
	}
	return err
}

// setModel 在插件改了模型名之后同步请求体(Gemini 的模型在路径里)。
func (r *request) setModel(model string) {
	old := r.model
	r.model, r.scope.Model = model, model
	if r.protocol == protoGemini {
		r.path = strings.Replace(r.path, "/"+old+":", "/"+model+":", 1)
		return
	}
	var doc map[string]any
	if json.Unmarshal(r.body, &doc) == nil && doc != nil {
		doc["model"] = model
		if b, err := json.Marshal(doc); err == nil {
			r.body = b
		}
	}
}

// pick 选出候选上游,再交给 route 钩子重排。
func (g *Gateway) pick(c *gin.Context, cl caller, req request) ([]*store.Upstream, *plugin.Halt) {
	prefer, _ := g.aff.Get(req.session)
	cands := g.sched.PickPrefer(req.model, cl.routes, prefer)
	if bound, ok := g.aff.Get(req.object); ok { // 续接的对象只存在于创建它的上游,不论档位都要回到那里
		cands = moveFirst(cands, bound)
	}
	if len(cands) == 0 || req.raw || !g.plugins.HasFor(plugin.HookRoute, req.scope) {
		return cands, nil
	}
	now := time.Now().In(g.loc)
	infos := make([]plugin.UpstreamInfo, len(cands))
	byID := map[int64]*store.Upstream{}
	for i, u := range cands {
		infos[i] = plugin.UpstreamInfo{ID: u.ID, Name: u.Label, Multiplier: upstream.Multiplier(u, now), Tier: u.Tier}
		byID[u.ID] = u
	}
	ids, halt := g.plugins.Route(c.Request.Context(), req.scope, infos)
	if halt != nil {
		return nil, halt
	}
	out := make([]*store.Upstream, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out, nil
}

// moveFirst 把 id 对应的上游挪到最前面;它不在候选里(正在冷却、被停用)时保持原样。
func moveFirst(list []*store.Upstream, id int64) []*store.Upstream {
	for i, u := range list {
		if u.ID == id {
			out := append([]*store.Upstream{u}, list[:i]...)
			return append(out, list[i+1:]...)
		}
	}
	return list
}

// safeHeaders 取出请求头给 auth 钩子看,不含凭据。
func safeHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "x-goog-api-key", "cookie":
			continue
		}
		out[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	return out
}

// parseRequest 取出模型名和是否流式。Gemini 的模型与动作在路径里,其余协议在请求体里。
func parseRequest(protocol, action string, body []byte) (model string, stream bool) {
	if protocol == protoGemini {
		name := strings.TrimPrefix(action, "/")
		if i := strings.IndexByte(name, ':'); i >= 0 {
			stream = strings.HasPrefix(name[i+1:], "stream")
			name = name[:i]
		}
		return name, stream
	}
	var p struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	_ = json.Unmarshal(body, &p)
	return p.Model, p.Stream
}

// attempt 是一次成功拿到的上游响应。
type attempt struct {
	resp    *http.Response
	u       *store.Upstream
	started time.Time
}

// dispatch 依次尝试候选上游,返回第一个可用的响应。失败的上游被记入调度冷却和被动探测。
// 三个返回值:成功的响应;最后一次失败的状态码;插件在发往上游前拒绝了请求。
func (g *Gateway) dispatch(ctx context.Context, in *http.Request, req request, candidates []*store.Upstream) (*attempt, int, *plugin.Halt) {
	var lastStatus int
	var missing *attempt // 按对象读取时,最近一个回答"不认识"的上游的回复
	dropMissing := func() {
		if missing != nil {
			_ = missing.resp.Body.Close()
			missing = nil
		}
	}
	now := time.Now().In(g.loc)
	for i, u := range candidates {
		if i >= maxAttempts {
			break
		}
		started := time.Now() // 首字时间、耗时都按这一次尝试算,不含之前失败上游的等待
		info := plugin.UpstreamInfo{ID: u.ID, Name: u.Label, Multiplier: upstream.Multiplier(u, now), Tier: u.Tier}
		body, hdr := req.upstreamBody, map[string]string(nil)
		scope := req.scope // 这一次尝试用哪个分组已经确定,按分组限定范围的插件从这里开始生效
		scope.GroupID = u.ID
		// 分组给模型起了别名时,发给上游的是真实名称;后面的插件钩子和请求都以改写后的为准
		attemptReq := req
		if real, ok := u.Serves(req.model); ok && real != req.model {
			body, attemptReq.path = withModel(req, body, real)
		}
		if !req.raw && g.plugins.HasFor(plugin.HookUpstreamRequest, scope) {
			out, halt := g.plugins.UpstreamRequest(ctx, plugin.UpstreamRequestInput{Scope: scope, Upstream: info, Attempt: i + 1, Retries: req.retries, Body: body, Headers: forwardHeaders(in, req)})
			if halt != nil {
				dropMissing()
				return nil, 0, halt
			}
			body, hdr = out.Body, out.Headers
		}
		resp, err := g.send(ctx, u, in, attemptReq, body, hdr)
		failing := err != nil || failover(resp.StatusCode) || (req.probe && resp.StatusCode == http.StatusNotFound)
		if (err != nil || resp.StatusCode >= 400) && !req.raw && g.plugins.HasFor(plugin.HookUpstreamError, scope) {
			ei := plugin.UpstreamErrorInput{Scope: scope, Upstream: info, Attempt: i + 1}
			if err != nil {
				ei.Error = simplifyErr(err)
			} else {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(bytes.NewReader(raw))
				ei.Status, ei.Body = resp.StatusCode, string(raw)
			}
			switch g.plugins.UpstreamError(ctx, ei) {
			case plugin.FailoverRetry:
				failing = true
			case plugin.FailoverStop:
				failing = false
				if err != nil {
					dropMissing()
					return nil, 0, nil
				}
			}
		}
		if !failing {
			dropMissing()
			return &attempt{resp: resp, u: u, started: started}, 0, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				dropMissing()
				return nil, 0, nil // 客户端已断开
			}
		} else {
			lastStatus = resp.StatusCode
			if req.probe && resp.StatusCode == http.StatusNotFound {
				// 这个上游只是不认识这个对象,上游本身没有问题。留下它的回复:都不认识时把 404 如实转给客户端
				dropMissing()
				missing = &attempt{resp: resp, u: u, started: started}
				continue
			}
			_ = resp.Body.Close()
		}
		g.sched.MarkFailed(u.ID)
		g.passive(u, false, time.Since(started), perf{})
	}
	return missing, lastStatus, nil
}

func simplifyErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

// forward 把请求发给上游并转发回复。插件要求重新生成时(completion 或 prefix 返回 retry),
// 丢弃这次回复,拼上插件给的提示再发一次,直到回复被接受或次数用完。
func (g *Gateway) forward(c *gin.Context, cl caller, req request, candidates []*store.Upstream) {
	ctx := c.Request.Context()
	var prev *store.Upstream
	// 重新生成的途中出错:前面被丢弃的回复已经消耗了用量,记在上一次用的上游名下
	failRetry := func(status int, msg string) {
		deny(c, status, msg)
		if prev != nil {
			g.record(cl, req, prev, status, req.carry, req.elapsed(req.began, time.Now()), perf{})
		}
	}
	for {
		res, lastStatus, halt := g.dispatch(ctx, c.Request, req, candidates)
		if halt != nil {
			g.stop(c, cl, req, halt)
			return
		}
		if res == nil {
			if ctx.Err() != nil {
				return
			}
			msg := "上游请求失败"
			if lastStatus != 0 {
				msg += "(最后一次状态码 " + http.StatusText(lastStatus) + ")"
			}
			failRetry(http.StatusBadGateway, msg)
			return
		}
		if req.began.IsZero() {
			req.began = res.started
		}
		req.scope.GroupID = res.u.ID
		rg := g.relay(c, cl, req, res.u, res.resp, res.started)
		if rg == nil {
			return
		}
		prev = res.u
		req = req.regenerated(rg)
		if err := req.prepare(); err != nil {
			failRetry(http.StatusBadGateway, err.Error())
			return
		}
	}
}

// failover 判断上游返回的状态码是否应该换一个上游重试。
func failover(status int) bool {
	return status >= 500 || status == http.StatusTooManyRequests || status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusPaymentRequired
}

// forwardHeaders 是会转给上游的客户端请求头(不含鉴权),插件的 upstream_request 钩子能看到它们。
func forwardHeaders(in *http.Request, req request) map[string]string {
	out := map[string]string{}
	for _, h := range []string{"Content-Type", "Accept", "Range", "Anthropic-Version", "Anthropic-Beta", "Openai-Beta", "User-Agent"} {
		if v := in.Header.Get(h); v != "" {
			out[h] = v
		}
	}
	if req.plan.tc != nil || req.internal {
		out["Content-Type"] = "application/json"
		delete(out, "Accept")
	}
	if req.plan.upstream == protoAnthropic && out["Anthropic-Version"] == "" {
		out["Anthropic-Version"] = "2023-06-01"
	}
	return out
}

// send 发出一次上游请求。hdr 是插件对请求头的改写,值为空表示删除。
func (g *Gateway) send(ctx context.Context, u *store.Upstream, in *http.Request, req request, body []byte, hdr map[string]string) (*http.Response, error) {
	q := url.Values{}
	for k, v := range req.query {
		q[k] = v
	}
	q.Del("key") // 客户端密钥不转发给上游
	var target string
	switch {
	case req.upstreamPath != "":
		target = upstream.Endpoint(u, req.upstreamPath)
	case req.plan.upstream == protoGemini:
		target = upstream.Root(u.BaseURL) + req.path
		if req.internal {
			q.Del("alt")
		}
	default:
		target = upstream.Endpoint(u, upstreamPaths[req.plan.upstream])
		q = nil // 其余协议的查询参数不属于上游接口
	}
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	method := req.method
	if method == "" {
		method = http.MethodPost
	}
	var payload io.Reader
	if method != http.MethodGet && method != http.MethodDelete {
		payload = bytes.NewReader(body)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, err
	}
	for k, v := range forwardHeaders(in, req) {
		hreq.Header.Set(k, v)
	}
	for k, v := range hdr {
		if v == "" {
			hreq.Header.Del(k)
		} else {
			hreq.Header.Set(k, v)
		}
	}
	hreq.Header.Set("Authorization", "Bearer "+u.APIKey)
	hreq.Header.Set("x-api-key", u.APIKey)
	hreq.Header.Set("x-goog-api-key", u.APIKey)
	if req.slow {
		return g.slow.Do(hreq)
	}
	return g.http.Do(hreq)
}

// relay 把上游的回复转给客户端。返回非 nil 表示插件要求重新生成:这次回复没有写给客户端,也没有记用量。
func (g *Gateway) relay(c *gin.Context, cl caller, req request, u *store.Upstream, resp *http.Response, started time.Time) *regen {
	defer resp.Body.Close()
	if req.plan.tc == nil {
		return g.relayRaw(c, cl, req, u, resp, started)
	}
	return g.relayConverted(c, cl, req, u, resp, started)
}

// discard 收下被丢弃的回复:它的用量带到重发的那次里一起记,上游本身是通的,按成功计入被动探测。
func (g *Gateway) discard(u *store.Upstream, started time.Time, sniff *usage.Sniffer, rg *regen) *regen {
	rg.used = sniff.Finish()
	g.passive(u, true, time.Since(started), perf{})
	return rg
}

func copyHeaders(c *gin.Context, h http.Header) {
	for k, vs := range h {
		switch http.CanonicalHeaderKey(k) {
		case "Content-Length", "Connection", "Transfer-Encoding", "Keep-Alive", "Content-Encoding":
			continue
		}
		for _, v := range vs {
			c.Writer.Header().Add(k, v)
		}
	}
}

// relayRaw 原样转发上游响应,同时提取用量。有插件处理输出时,按事件或整体缓冲后再转发。
func (g *Gateway) relayRaw(c *gin.Context, cl caller, req request, u *store.Upstream, resp *http.Response, started time.Time) *regen {
	isSSE := strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")
	pipe := g.pipe(req, u, resp.StatusCode)
	sniff := usage.NewSniffer(isSSE)
	ctx := c.Request.Context()

	switch {
	case !isSSE && pipe.wantsBody():
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRequestBody))
		if err != nil {
			if clientGone(c) {
				g.finishAborted(cl, req, u, sniff, started)
				return nil
			}
			g.sched.MarkFailed(u.ID)
			deny(c, http.StatusBadGateway, "读取上游响应失败")
			g.passive(u, false, time.Since(started), perf{})
			return nil
		}
		_, _ = sniff.Write(raw)
		out, halt, rg := pipe.body(ctx, raw)
		if rg != nil {
			return g.discard(u, started, sniff, rg)
		}
		if halt != nil {
			deny(c, halt.Status, halt.Message)
			g.finish(cl, req, u, halt.Status, sniff, started, true)
			return nil
		}
		copyHeaders(c, resp.Header)
		c.Writer.WriteHeader(resp.StatusCode)
		_, _ = c.Writer.Write(out)
		g.finish(cl, req, u, resp.StatusCode, sniff, started, true)
		return nil

	case isSSE && pipe.wantsEvents():
		gt := pipe.gate()
		// 有开头缓冲时,响应头要等判定放行后才写,重新生成时客户端什么也没收到
		opened := false
		open := func() {
			if !opened {
				copyHeaders(c, resp.Header)
				c.Writer.WriteHeader(resp.StatusCode)
				opened = true
			}
		}
		emit := func(ev sseEvent) {
			if out, keep := pipe.event(ctx, ev); keep {
				open()
				_, _ = io.WriteString(c.Writer, formatSSE(out))
				c.Writer.Flush()
			}
		}
		if gt == nil {
			open()
		}
		reader := newSSEReader(io.TeeReader(resp.Body, sniff))
		broken := false
		for {
			ev, err := reader.Next()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					if clientGone(c) {
						g.finishAborted(cl, req, u, sniff, started)
						return nil
					}
					g.sched.MarkFailed(u.ID)
					broken = true
				}
				break
			}
			if gt == nil {
				emit(ev)
				continue
			}
			out, rg := gt.feed(ctx, ev)
			if rg != nil {
				return g.discard(u, started, sniff, rg)
			}
			for _, e := range out {
				emit(e)
			}
		}
		if gt != nil {
			var out []sseEvent
			if broken {
				out = gt.flush()
			} else {
				var rg *regen
				if out, rg = gt.end(ctx); rg != nil {
					return g.discard(u, started, sniff, rg)
				}
			}
			for _, e := range out {
				emit(e)
			}
		}
		open()
		pipe.done(ctx)
		g.finish(cl, req, u, resp.StatusCode, sniff, started, !broken)
		return nil
	}

	copyHeaders(c, resp.Header)
	c.Writer.WriteHeader(resp.StatusCode)
	buf := make([]byte, 16<<10)
	broken := false
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			_, _ = c.Writer.Write(buf[:n])
			_, _ = sniff.Write(buf[:n])
			c.Writer.Flush()
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				if clientGone(c) {
					g.finishAborted(cl, req, u, sniff, started)
					return nil
				}
				g.sched.MarkFailed(u.ID)
				broken = true
			}
			break
		}
	}
	g.finish(cl, req, u, resp.StatusCode, sniff, started, !broken)
	return nil
}

// relayConverted 把上游响应转换成客户端协议再输出。
func (g *Gateway) relayConverted(c *gin.Context, cl caller, req request, u *store.Upstream, resp *http.Response, started time.Time) *regen {
	tc := req.plan.tc
	ctx := c.Request.Context()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		writeError(c, req.protocol, resp.StatusCode, upstreamMessage(raw))
		g.record(cl, req, u, resp.StatusCode, req.withCarry(usage.Tokens{}), req.elapsed(started, time.Now()), perf{})
		g.passive(u, true, time.Since(started), perf{}) // 能收到上游的业务错误说明上游本身是通的
		return nil
	}
	pipe := g.pipe(req, u, resp.StatusCode)

	if !req.stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRequestBody))
		if err != nil {
			if clientGone(c) {
				g.finishAborted(cl, req, u, usage.NewSniffer(false), started)
				return nil
			}
			g.sched.MarkFailed(u.ID)
			writeError(c, req.protocol, http.StatusBadGateway, "读取上游响应失败")
			g.passive(u, false, time.Since(started), perf{})
			return nil
		}
		sniff := usage.NewSniffer(false)
		_, _ = sniff.Write(raw)
		out, err := tc.Response(raw)
		if err != nil {
			writeError(c, req.protocol, http.StatusBadGateway, err.Error())
			g.finish(cl, req, u, http.StatusBadGateway, sniff, started, false)
			return nil
		}
		out, halt, rg := pipe.body(ctx, out)
		if rg != nil {
			return g.discard(u, started, sniff, rg)
		}
		if halt != nil {
			writeError(c, req.protocol, halt.Status, halt.Message)
			g.finish(cl, req, u, halt.Status, sniff, started, true)
			return nil
		}
		c.Data(http.StatusOK, "application/json", out)
		g.finish(cl, req, u, http.StatusOK, sniff, started, true)
		return nil
	}

	// 有开头缓冲时,响应头要等判定放行后才写,重新生成时客户端什么也没收到
	gt := pipe.gate()
	opened := false
	open := func() {
		if !opened {
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			c.Writer.Header().Set("Cache-Control", "no-cache")
			c.Writer.Header().Set("X-Accel-Buffering", "no")
			c.Writer.WriteHeader(http.StatusOK)
			opened = true
		}
	}
	if gt == nil {
		open()
	}

	sniff := usage.NewSniffer(true)
	reader := newSSEReader(io.TeeReader(resp.Body, sniff))
	conv := tc.Stream()
	var redo *regen
	emit := func(ev sseEvent) {
		if out, keep := pipe.event(ctx, ev); keep {
			open()
			_, _ = io.WriteString(c.Writer, formatSSE(out))
		}
	}
	write := func(texts []string) {
		for _, t := range texts {
			if !pipe.wantsEvents() {
				open()
				_, _ = io.WriteString(c.Writer, t)
				continue
			}
			for _, ev := range parseSSEText(t) {
				if gt == nil {
					emit(ev)
					continue
				}
				out, rg := gt.feed(ctx, ev)
				if rg != nil {
					redo = rg
					return
				}
				for _, e := range out {
					emit(e)
				}
			}
		}
		if len(texts) > 0 && opened {
			c.Writer.Flush()
		}
	}
	broken := false
	for {
		ev, err := reader.Next()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				if clientGone(c) {
					g.finishAborted(cl, req, u, sniff, started)
					return nil
				}
				g.sched.MarkFailed(u.ID)
				broken = true
			}
			break
		}
		if write(conv.Feed(ev)); redo != nil {
			return g.discard(u, started, sniff, redo)
		}
	}
	if write(conv.Finish()); redo != nil {
		return g.discard(u, started, sniff, redo)
	}
	if gt != nil {
		var out []sseEvent
		if broken {
			out = gt.flush()
		} else {
			var rg *regen
			if out, rg = gt.end(ctx); rg != nil {
				return g.discard(u, started, sniff, rg)
			}
		}
		for _, e := range out {
			emit(e)
		}
	}
	open()
	c.Writer.Flush()
	pipe.done(ctx)
	g.finish(cl, req, u, http.StatusOK, sniff, started, !broken)
	return nil
}

// upstreamMessage 从上游错误响应里取出可读的信息。
func upstreamMessage(raw []byte) string {
	var p struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &p) == nil {
		if p.Error.Message != "" {
			return p.Error.Message
		}
		if p.Message != "" {
			return p.Message
		}
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > 300 {
		s = s[:300]
	}
	if s == "" {
		return "上游返回错误"
	}
	return s
}

// perf 是一次请求测得的首字时间和生成速度,非流式或输出太短时对应字段为 nil。
type perf struct {
	ttft *int
	tps  *float64
}

// statusClientClosed 记在用量日志里,表示客户端在响应完成前自己断开了(沿用 nginx 的 499)。
const statusClientClosed = 499

// clientGone 报告客户端是否已经断开。读上游中途出错时要先看这个:客户端自己走了(手动取消、
// 超时放弃)不是上游的错,不能让上游冷却,也不能记一次被动失败。
func clientGone(c *gin.Context) bool { return c.Request.Context().Err() != nil }

// finishAborted 为客户端中途断开的请求收尾:已经产生的用量照常记,但不动上游的冷却和被动探测。
func (g *Gateway) finishAborted(cl caller, req request, u *store.Upstream, sniff *usage.Sniffer, started time.Time) {
	end := time.Now()
	tokens := sniff.Finish()
	g.record(cl, req, u, statusClientClosed, req.withCarry(tokens), req.elapsed(started, end), perf{})
}

// finish 在响应结束后统一收尾:提取用量、算出首字与速度,写用量日志并更新被动探测记录。
func (g *Gateway) finish(cl caller, req request, u *store.Upstream, status int, sniff *usage.Sniffer, started time.Time, ok bool) {
	end := time.Now()
	tokens := sniff.Finish()
	if status < 400 {
		g.aff.Put(req.session, u.ID)
		if id := sniff.ID(); id != "" && (req.protocol == protoResponses || req.raw) {
			g.aff.Put("id:"+id, u.ID)
		}
	}
	var p perf
	if first, has := sniff.FirstTokenAt(); has {
		ms := int(first.Sub(started).Milliseconds())
		p = perf{ttft: &ms, tps: usage.TPS(tokens.Output, first, end)}
	}
	// 首字时间和速度只看最后这次生成;用量和耗时包含被丢弃的那些轮
	g.record(cl, req, u, status, req.withCarry(tokens), req.elapsed(started, end), p)
	g.passive(u, ok, end.Sub(started), p)
}

// passive 把一次真实请求记为这个上游的一条探测数据,关闭主动探测的上游完全依靠它判断状态。
func (g *Gateway) passive(u *store.Upstream, ok bool, took time.Duration, p perf) {
	_ = g.st.AddProbe(context.Background(), u.ID, store.Probe{OK: ok, LatencyMS: int(took.Milliseconds()), TTFTMS: p.ttft, TPS: p.tps, Source: "passive"})
}

// record 写用量日志。上游倍率和按官方价估算的标准消耗只用于统计,不扣费。
func (g *Gateway) record(cl caller, req request, u *store.Upstream, status int, use usage.Tokens, took time.Duration, p perf) {
	ctx := context.Background()
	now := time.Now().In(g.loc)
	mult := upstream.Multiplier(u, now)
	info := plugin.UpstreamInfo{ID: u.ID, Name: u.Label, Multiplier: mult, Tier: u.Tier}
	if g.plugins.HasFor(plugin.HookUsage, req.scope) {
		adj := g.plugins.Usage(ctx, plugin.UsageInput{
			Scope: req.scope, Status: status, Upstream: info, Input: use.Input, Output: use.Output,
			CacheRead: use.CacheRead, CacheWrite: use.CacheWrite, LatencyMS: took.Milliseconds(), Retries: req.retries,
		})
		use = usage.Tokens{Input: adj.Input, Output: adj.Output, CacheRead: adj.CacheRead, CacheWrite: adj.CacheWrite}
	}
	var standard float64
	if status < 400 {
		if price, err := g.st.PriceFor(ctx, req.model); err == nil && price != nil {
			standard = standardCost(price, use)
		}
	}
	model := req.model
	if model == "" { // 没有模型的请求(按 ID 读取对象)用接口名代替
		model = req.protocol
	}
	_ = g.st.AddUsage(ctx, store.UsageLog{
		UserID: cl.user.ID, KeyID: cl.keyID, UpstreamID: u.ID, Model: model, Protocol: req.protocol,
		InputTokens: use.Input, OutputTokens: use.Output, CacheRead: use.CacheRead, CacheWrite: use.CacheWrite,
		Multiplier: mult, StandardCost: standard, Status: status, LatencyMS: int(took.Milliseconds()),
		TTFTMS: p.ttft, TPS: p.tps,
	})
	g.plugins.Finish(plugin.UsageInput{
		Scope: req.scope, Status: status, Upstream: info, Input: use.Input, Output: use.Output,
		CacheRead: use.CacheRead, CacheWrite: use.CacheWrite, StandardCost: standard, LatencyMS: took.Milliseconds(), Retries: req.retries,
	})
}

// priceCost 按单价计算一次用量的费用(美元)。缓存单价未设置时按输入单价计。
func priceCost(p *store.Price, u usage.Tokens) float64 {
	return tokenCost(u, p.InputPerM, p.OutPerM, p.CacheReadPerM, p.CacheWritePerM)
}

// standardCost 是同样的 token 按官方价计的消耗。没有同步过官方价的模型,以它的单价为标准。
func standardCost(p *store.Price, u usage.Tokens) float64 {
	if p.RefInputPerM == nil || p.RefOutPerM == nil {
		return priceCost(p, u)
	}
	return tokenCost(u, *p.RefInputPerM, *p.RefOutPerM, p.RefCacheReadPerM, p.RefCacheWritePerM)
}

func tokenCost(u usage.Tokens, input, output float64, cacheRead, cacheWrite *float64) float64 {
	read, write := input, input
	if cacheRead != nil {
		read = *cacheRead
	}
	if cacheWrite != nil {
		write = *cacheWrite
	}
	return (float64(u.Input)*input + float64(u.Output)*output + float64(u.CacheRead)*read + float64(u.CacheWrite)*write) / 1e6
}
