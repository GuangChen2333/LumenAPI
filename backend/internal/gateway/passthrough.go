package gateway

import (
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/plugin"
)

// registerPassthrough 注册原样转发的接口:请求和响应都不做协议转换,只负责选上游、故障转移和记用量。
// 请求体里有 model 的按模型挑上游;没有 model 的(按 ID 读取、删除、列表)按对象所在的上游转发。
func (g *Gateway) registerPassthrough(r gin.IRoutes) {
	for _, p := range []struct {
		path, label string
		slow        bool
	}{
		{"/v1/embeddings", "embeddings", false},
		{"/v1/completions", "completions", false},
		{"/v1/moderations", "moderations", false},
		{"/v1/rerank", "rerank", false},
		{"/v1/images/generations", "images", true},
		{"/v1/images/edits", "images", true},
		{"/v1/images/variations", "images", true},
		{"/v1/audio/speech", "audio", true},
		{"/v1/audio/transcriptions", "audio", true},
		{"/v1/audio/translations", "audio", true},
		{"/v1/videos", "videos", true},
	} {
		r.POST(p.path, g.passthrough(p.label, p.slow))
	}
	// Responses 的子路径:compact、input_tokens、{id}/cancel 等;以及读取和删除已有的对象
	r.POST("/v1/responses/*subpath", g.passthrough("responses", false))
	r.GET("/v1/responses/*subpath", g.passthrough("responses", false))
	r.DELETE("/v1/responses/*subpath", g.passthrough("responses", false))
	r.POST("/v1/videos/*subpath", g.passthrough("videos", true))
	r.GET("/v1/videos", g.passthrough("videos", true))
	r.GET("/v1/videos/*subpath", g.passthrough("videos", true))
	r.DELETE("/v1/videos/*subpath", g.passthrough("videos", true))
}

func (g *Gateway) passthrough(label string, slow bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set("protocol", label)
		cl := c.MustGet("caller").(caller)
		ctx := c.Request.Context()
		var body []byte
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodDelete {
			var err error
			if body, err = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBody)); err != nil {
				deny(c, http.StatusRequestEntityTooLarge, "请求体过大或读取失败")
				return
			}
		}
		ct := c.Request.Header.Get("Content-Type")
		req := request{
			protocol: label, model: modelOf(ct, body), body: body, upstreamBody: body, path: c.Request.URL.Path, query: c.Request.URL.Query(),
			raw: true, method: c.Request.Method, upstreamPath: c.Request.URL.EscapedPath(), slow: slow, contentType: ct,
		}
		req.scope = plugin.Scope{KeyID: cl.keyID, KeyName: cl.keyName, Model: req.model, Protocol: label}
		req.probe = req.model == ""
		req.object = g.objectKey(req.path)
		if req.object != "" {
			req.probe = false // 已经知道对象在哪个上游
		}

		if g.plugins.Has(plugin.HookAuth) {
			if halt := g.plugins.Auth(ctx, plugin.AuthInput{Scope: req.scope, Path: req.path, Method: req.method, IP: c.ClientIP(), Headers: safeHeaders(c.Request.Header)}); halt != nil {
				if halt.Respond != nil { // 这类接口没有可以直接作答的内容,按拒绝处理
					deny(c, http.StatusForbidden, "请求被插件拒绝")
				} else {
					deny(c, halt.Status, halt.Message)
				}
				return
			}
		}
		cands, _ := g.pick(c, cl, req)
		if len(cands) == 0 {
			msg := "没有可用的上游"
			if req.model != "" {
				msg += "提供模型 " + req.model
			}
			deny(c, http.StatusServiceUnavailable, msg)
			return
		}
		g.forward(c, cl, req, cands)
	}
}

// objectKey 在路径里找已经记录过的对象 ID(resp_…、video_… 等),返回它的粘性键。
func (g *Gateway) objectKey(path string) string {
	for _, seg := range strings.Split(path, "/") {
		if _, ok := g.aff.Get("id:" + seg); ok {
			return "id:" + seg
		}
	}
	return ""
}
