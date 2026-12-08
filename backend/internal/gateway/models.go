package gateway

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/plugin"
)

// modelList 是这把密钥能请求的模型,经过 models 钩子改写。
func (g *Gateway) modelList(c *gin.Context, cl caller) []string {
	list := g.sched.Models(cl.routes)
	if g.plugins.Has(plugin.HookModels) {
		list = g.plugins.Models(c.Request.Context(), plugin.Scope{KeyID: cl.keyID, KeyName: cl.keyName}, list)
	}
	return list
}

// modelObject 同时带上 OpenAI 和 Anthropic 两家模型对象的字段,两边的 SDK 都能解析。
func modelObject(id string) gin.H {
	return gin.H{
		"id": id, "object": "model", "owned_by": "lumen", "created": 0,
		"type": "model", "display_name": id, "created_at": "1970-01-01T00:00:00Z",
	}
}

func (g *Gateway) models(c *gin.Context) {
	cl := c.MustGet("caller").(caller)
	data := []gin.H{}
	for _, m := range g.modelList(c, cl) {
		data = append(data, modelObject(m))
	}
	out := gin.H{"object": "list", "data": data, "has_more": false, "first_id": nil, "last_id": nil}
	if len(data) > 0 {
		out["first_id"], out["last_id"] = data[0]["id"], data[len(data)-1]["id"]
	}
	c.JSON(http.StatusOK, out)
}

// model 返回单个模型。模型名里可以带斜杠(例如 vendor/model),所以路径参数取整个后缀。
func (g *Gateway) model(c *gin.Context) {
	cl := c.MustGet("caller").(caller)
	id := strings.TrimPrefix(c.Param("model"), "/")
	if id == "" {
		g.models(c)
		return
	}
	for _, m := range g.modelList(c, cl) {
		if m == id {
			c.JSON(http.StatusOK, modelObject(m))
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": gin.H{"message": "模型 " + id + " 不存在或这把密钥不能使用", "type": "invalid_request_error", "code": "model_not_found"},
		"type":  "error",
	})
}

// geminiModels 响应 Gemini 的 GET /v1beta/models 和 /v1beta/models/{model}。
func (g *Gateway) geminiModels(c *gin.Context) {
	c.Set("protocol", protoGemini)
	cl := c.MustGet("caller").(caller)
	name := strings.TrimPrefix(strings.TrimPrefix(c.Param("name"), "/"), "models/")
	list := g.modelList(c, cl)
	if name == "" {
		data := []gin.H{}
		for _, m := range list {
			data = append(data, geminiModel(m))
		}
		c.JSON(http.StatusOK, gin.H{"models": data})
		return
	}
	for _, m := range list {
		if m == name {
			c.JSON(http.StatusOK, geminiModel(m))
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": http.StatusNotFound, "message": "models/" + name + " 不存在或这把密钥不能使用", "status": "NOT_FOUND"}})
}

func geminiModel(id string) gin.H {
	methods := []string{"generateContent", "streamGenerateContent", "countTokens"}
	if strings.Contains(strings.ToLower(id), "embed") {
		methods = []string{"embedContent", "batchEmbedContents", "countTokens"}
	}
	return gin.H{"name": "models/" + id, "version": "1", "displayName": id, "description": "", "supportedGenerationMethods": methods}
}
