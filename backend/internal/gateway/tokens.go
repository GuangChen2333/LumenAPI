package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/plugin"
)

// countTokens 响应 POST /v1/messages/count_tokens。
// Claude 模型先问上游;上游不支持这个接口、或没有可用上游时,返回本地估算值,客户端用它来管理上下文长度。
func (g *Gateway) countTokens(c *gin.Context) {
	c.Set("protocol", protoAnthropic)
	cl := c.MustGet("caller").(caller)
	body, req, ok := g.lightRequest(c, cl, protoAnthropic)
	if !ok {
		return
	}
	if modelFamily(req.model) == "claude" {
		req.plan = plan{upstream: protoAnthropic}
		req.upstreamPath = "/v1/messages/count_tokens"
		if cands, _ := g.pick(c, cl, req); len(cands) > 0 {
			res, _, _ := g.dispatch(c.Request.Context(), c.Request, req, cands)
			if res != nil {
				raw, _ := io.ReadAll(io.LimitReader(res.resp.Body, 1<<20))
				_ = res.resp.Body.Close()
				if res.resp.StatusCode/100 == 2 {
					c.Data(res.resp.StatusCode, "application/json", raw)
					return
				}
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"input_tokens": estimateTokens(body)})
}

// lightRequest 读取请求体并跑 auth 钩子,供不走完整转发流程的接口使用(计数、协议转换后的嵌入)。
func (g *Gateway) lightRequest(c *gin.Context, cl caller, protocol string) ([]byte, request, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBody))
	if err != nil {
		deny(c, http.StatusRequestEntityTooLarge, "请求体过大或读取失败")
		return nil, request{}, false
	}
	req := request{protocol: protocol, body: body, upstreamBody: body, path: c.Request.URL.Path, query: c.Request.URL.Query(), raw: true}
	req.model, _ = parseRequest(protocol, c.Param("action"), body)
	if req.model == "" {
		deny(c, http.StatusBadRequest, "请求里没有指定模型")
		return nil, req, false
	}
	req.scope = plugin.Scope{KeyID: cl.keyID, KeyName: cl.keyName, Model: req.model, Protocol: protocol}
	if g.plugins.Has(plugin.HookAuth) {
		if halt := g.plugins.Auth(c.Request.Context(), plugin.AuthInput{Scope: req.scope, Path: req.path, Method: c.Request.Method, IP: c.ClientIP(), Headers: safeHeaders(c.Request.Header)}); halt != nil {
			if halt.Respond != nil {
				deny(c, http.StatusForbidden, "请求被插件拒绝")
			} else {
				deny(c, halt.Status, halt.Message)
			}
			return nil, req, false
		}
	}
	return body, req, true
}

// gemini 处理 POST /v1beta/models/{model}:{action}。
// 生成类动作交给协议转换;计数和嵌入在非 Gemini 模型上没有现成的转换路径,在这里单独处理。
func (g *Gateway) gemini(c *gin.Context) {
	c.Set("protocol", protoGemini)
	action := strings.TrimPrefix(c.Param("action"), "/")
	model, verb, _ := strings.Cut(action, ":")
	if modelFamily(model) == "gemini" {
		g.proxy(protoGemini)(c) // 上游原生支持,原样转发
		return
	}
	switch verb {
	case "generateContent", "streamGenerateContent":
		g.proxy(protoGemini)(c)
	case "countTokens":
		cl := c.MustGet("caller").(caller)
		body, _, ok := g.lightRequest(c, cl, protoGemini)
		if ok {
			c.JSON(http.StatusOK, gin.H{"totalTokens": estimateTokens(body)})
		}
	case "embedContent", "batchEmbedContents":
		g.geminiEmbed(c, model, verb == "batchEmbedContents")
	default:
		deny(c, http.StatusBadRequest, "模型 "+model+" 不支持 "+verb)
	}
}

// geminiEmbed 把 Gemini 的嵌入请求转成 OpenAI 的 /v1/embeddings,再把结果转回来。
func (g *Gateway) geminiEmbed(c *gin.Context, model string, batch bool) {
	cl := c.MustGet("caller").(caller)
	_, req, ok := g.lightRequest(c, cl, protoGemini)
	if !ok {
		return
	}
	req.plan = plan{upstream: protoChat, tc: &geminiEmbedding{model: model, batch: batch}}
	req.upstreamPath = "/v1/embeddings"
	req.query = nil
	if err := req.prepare(); err != nil {
		deny(c, http.StatusBadRequest, err.Error())
		return
	}
	cands, _ := g.pick(c, cl, req)
	if len(cands) == 0 {
		deny(c, http.StatusServiceUnavailable, "没有可用的上游提供模型 "+model)
		return
	}
	g.forward(c, cl, req, cands)
}

// geminiEmbedding 在 Gemini 的 embedContent / batchEmbedContents 与 OpenAI 的 embeddings 之间转换。
type geminiEmbedding struct {
	model string
	batch bool
}

type embedRequest struct {
	Content struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	} `json:"content"`
	OutputDimensionality int `json:"outputDimensionality"`
}

func (c embedRequest) text() string {
	var parts []string
	for _, p := range c.Content.Parts {
		parts = append(parts, p.Text)
	}
	return strings.Join(parts, "\n")
}

func (t *geminiEmbedding) Request(body []byte) ([]byte, error) {
	out := map[string]any{"model": t.model}
	if t.batch {
		var in struct {
			Requests []embedRequest `json:"requests"`
		}
		if err := json.Unmarshal(body, &in); err != nil || len(in.Requests) == 0 {
			return nil, fmt.Errorf("batchEmbedContents 请求无效")
		}
		inputs := make([]string, len(in.Requests))
		for i, r := range in.Requests {
			inputs[i] = r.text()
			if r.OutputDimensionality > 0 {
				out["dimensions"] = r.OutputDimensionality
			}
		}
		out["input"] = inputs
	} else {
		var in embedRequest
		if err := json.Unmarshal(body, &in); err != nil || in.text() == "" {
			return nil, fmt.Errorf("embedContent 请求无效")
		}
		out["input"] = in.text()
		if in.OutputDimensionality > 0 {
			out["dimensions"] = in.OutputDimensionality
		}
	}
	return json.Marshal(out)
}

func (t *geminiEmbedding) Response(body []byte) ([]byte, error) {
	var in struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &in); err != nil || len(in.Data) == 0 {
		return nil, fmt.Errorf("上游的嵌入响应无法解析")
	}
	if !t.batch {
		return json.Marshal(gin.H{"embedding": gin.H{"values": in.Data[0].Embedding}})
	}
	list := make([]gin.H, len(in.Data))
	for i, d := range in.Data {
		list[i] = gin.H{"values": d.Embedding}
	}
	return json.Marshal(gin.H{"embeddings": list})
}

func (t *geminiEmbedding) Stream() streamConv { return nil }

// 图片没有办法在本地数 token,按一张图的大致开销计。
const imageTokens = 1500

// skipKeys 是请求里不含提示词内容的字段,数 token 时跳过。
var skipKeys = map[string]bool{
	"model": true, "type": true, "role": true, "id": true, "tool_use_id": true, "stream": true, "max_tokens": true,
	"temperature": true, "top_p": true, "top_k": true, "media_type": true, "mime_type": true, "mimeType": true,
}

// estimateTokens 粗略估算请求的输入 token 数:英文约 4 个字符一个 token,中日韩等字符约一个字一个 token。
// 它不是精确值,只在上游没有计数接口时用来让客户端管理上下文。
func estimateTokens(body []byte) int {
	var v any
	n := 0
	if json.Unmarshal(body, &v) != nil {
		n = textTokens(string(body))
	} else {
		n = walkTokens(v, false)
	}
	return max(n, 1)
}

func walkTokens(v any, isProps bool) int {
	switch t := v.(type) {
	case string:
		return textTokens(t)
	case []any:
		n := 0
		for _, c := range t {
			n += walkTokens(c, false)
		}
		return n
	case map[string]any:
		if kind, _ := t["type"].(string); kind == "image" || kind == "image_url" || kind == "input_image" {
			return imageTokens
		}
		if _, ok := t["inlineData"]; ok {
			return imageTokens
		}
		n := 0
		for k, c := range t {
			if skipKeys[k] && !isProps {
				continue
			}
			if isProps { // 工具参数的字段名也是提示词的一部分
				n += textTokens(k)
			}
			n += walkTokens(c, k == "properties")
		}
		return n
	}
	return 0
}

func textTokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	return int(math.Ceil(float64(ascii)/4 + float64(other)*0.8))
}
