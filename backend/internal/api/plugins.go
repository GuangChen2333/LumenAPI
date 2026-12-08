package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/plugin"
	"github.com/lumenapi/lumenapi/internal/store"
)

type pluginInput struct {
	Name    string            `json:"name"`
	Note    string            `json:"note"`
	Source  string            `json:"source"`
	Enabled *bool             `json:"enabled"`
	Config  json.RawMessage   `json:"config"`
	Match   store.PluginMatch `json:"match"`
}

// pluginView 是列表和详情里一个插件的样子:存储的字段加上装载后的元信息。
type pluginView struct {
	store.Plugin
	Hooks       []plugin.Hook               `json:"hooks"`
	Permissions []string                    `json:"permissions"`
	ConfigForm  plugin.Fields               `json:"config_form"`
	Tick        string                      `json:"tick"`
	FailClosed  []string                    `json:"fail_closed"`
	Error       string                      `json:"error"`
	Stats       map[string]plugin.HookStats `json:"stats"`
}

func (a *API) viewPlugin(p store.Plugin, loaded map[int64]plugin.Loaded, broken map[int64]string) pluginView {
	v := pluginView{Plugin: p, Hooks: []plugin.Hook{}, Permissions: []string{}, ConfigForm: plugin.Fields{}, FailClosed: []string{}, Error: broken[p.ID], Stats: a.plugins.Stats(p.ID)}
	if l, ok := loaded[p.ID]; ok {
		v.Hooks, v.Tick = l.Hooks, l.Meta.Tick
		if l.Meta.Permissions != nil {
			v.Permissions = l.Meta.Permissions
		}
		if l.Meta.Config != nil {
			v.ConfigForm = l.Meta.Config
		}
		if l.Meta.FailClosed != nil {
			v.FailClosed = l.Meta.FailClosed
		}
	}
	if v.Config == nil {
		v.Config = json.RawMessage(`{}`)
	}
	return v
}

func (a *API) listPlugins(c *gin.Context) {
	list, err := a.st.ListPlugins(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	loaded, broken := a.plugins.Loaded(), a.plugins.Broken()
	out := make([]pluginView, 0, len(list))
	for _, p := range list {
		out = append(out, a.viewPlugin(p, loaded, broken))
	}
	c.JSON(http.StatusOK, out)
}

// valid 校验并整理输入。请求没带 config 时沿用 keep(已保存的配置),并丢掉在新代码下已经不合法的项;
// 带了 config 就按声明校验类型,但不要求必填项已填,那是配置页保存时的事。
func (in *pluginInput) valid(keep json.RawMessage) string {
	in.Name = strings.TrimSpace(in.Name)
	if len([]rune(in.Name)) > 80 {
		return "名称不能超过 80 个字符"
	}
	if len([]rune(in.Note)) > 500 {
		return "备注不能超过 500 个字符"
	}
	for _, p := range in.Match.Protocols {
		switch p {
		case "openai-chat", "responses", "anthropic", "gemini":
		default:
			return "未知的协议 " + p
		}
	}
	prog, err := plugin.Compile(in.Source)
	if err != nil {
		return err.Error()
	}
	schema := prog.Meta().Config
	if len(in.Config) == 0 {
		in.Config = plugin.SanitizeConfig(schema, keep)
	} else if in.Config, err = plugin.ValidateConfig(schema, in.Config, false); err != nil {
		return err.Error()
	}
	if len(in.Match.Groups) > 0 {
		if err := plugin.CheckGroupScope(prog.DeclaredHooks()); err != nil {
			return err.Error()
		}
	}
	return ""
}

func (in *pluginInput) toPlugin() store.Plugin {
	p := store.Plugin{Name: in.Name, Note: in.Note, Source: in.Source, Enabled: true, Config: in.Config, Match: in.Match}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	return p
}

func (a *API) reloadPlugins(ctx context.Context) { _ = a.plugins.Reload(ctx) }

func (a *API) respondPlugin(c *gin.Context, status int, p *store.Plugin) {
	c.JSON(status, a.viewPlugin(*p, a.plugins.Loaded(), a.plugins.Broken()))
}

func (a *API) createPlugin(c *gin.Context) {
	var in pluginInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if msg := in.valid(nil); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	pl := in.toPlugin()
	p, err := a.st.CreatePlugin(c.Request.Context(), &pl)
	if err != nil {
		serverError(c, err)
		return
	}
	a.reloadPlugins(c.Request.Context())
	a.respondPlugin(c, http.StatusCreated, p)
}

func (a *API) updatePlugin(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var in pluginInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	cur, err := a.st.GetPlugin(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	if msg := in.valid(cur.Config); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	pl := in.toPlugin()
	pl.ID = id
	p, err := a.st.UpdatePlugin(c.Request.Context(), &pl)
	if err != nil {
		serverError(c, err)
		return
	}
	a.reloadPlugins(c.Request.Context())
	a.respondPlugin(c, http.StatusOK, p)
}

// updatePluginConfig 只保存配置:按插件声明的表单校验,必填项没填会被拒绝。
func (a *API) updatePluginConfig(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var in struct {
		Config json.RawMessage `json:"config"`
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	cur, err := a.st.GetPlugin(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	prog, err := plugin.Compile(cur.Source)
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if cur.Config, err = plugin.ValidateConfig(prog.Meta().Config, in.Config, true); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	p, err := a.st.UpdatePlugin(c.Request.Context(), cur)
	if err != nil {
		serverError(c, err)
		return
	}
	a.reloadPlugins(c.Request.Context())
	a.respondPlugin(c, http.StatusOK, p)
}

func (a *API) deletePlugin(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := a.st.DeletePlugin(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	a.reloadPlugins(c.Request.Context())
	c.Status(http.StatusNoContent)
}

func (a *API) orderPlugins(c *gin.Context) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := a.st.ReorderPlugins(c.Request.Context(), in.IDs); err != nil {
		serverError(c, err)
		return
	}
	a.reloadPlugins(c.Request.Context())
	a.listPlugins(c)
}

func (a *API) pluginLogs(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	n := 100
	if v, err := strconv.Atoi(c.Query("limit")); err == nil && v > 0 && v <= 200 {
		n = v
	}
	a.plugins.FlushLogs(c.Request.Context())
	logs, err := a.st.PluginLogs(c.Request.Context(), id, n)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, logs)
}

func (a *API) clearPluginLogs(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	a.plugins.FlushLogs(c.Request.Context())
	if err := a.st.ClearPluginLogs(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *API) pluginKV(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	kv := a.plugins.KVOf(id)
	if kv == nil {
		c.JSON(http.StatusOK, gin.H{})
		return
	}
	c.JSON(http.StatusOK, kv.Snapshot())
}

func (a *API) clearPluginKV(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if kv := a.plugins.KVOf(id); kv != nil {
		kv.Clear()
		a.plugins.Flush(c.Request.Context())
	} else if err := a.st.ClearPluginKV(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// testPlugins 用一个示例请求试运行钩子,不访问上游。hooks 默认是 request 和 prompt;
// 加上 prefix、completion 时,用 sample 里的回复样本试运行输出类钩子,返回是否重新生成和重发的请求体。
// 带 source 时只运行这份源码(还没保存或没启用的插件);否则按当前启用的插件顺序运行。
func (a *API) testPlugins(c *gin.Context) {
	var in struct {
		Source   string            `json:"source"`
		Config   json.RawMessage   `json:"config"`
		Match    store.PluginMatch `json:"match"`
		Protocol string            `json:"protocol"`
		Stream   bool              `json:"stream"`
		KeyID    int64             `json:"key_id"`
		Model    string            `json:"model"`
		Body     json.RawMessage   `json:"body"`
		Hooks    []plugin.Hook     `json:"hooks"`
		Sample   *plugin.Sample    `json:"sample"`
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	output := false
	for _, h := range in.Hooks {
		switch h {
		case plugin.HookRequest, plugin.HookPrompt:
		case plugin.HookPrefix, plugin.HookCompletion:
			output = true
		default:
			fail(c, http.StatusBadRequest, "试运行支持的钩子:request、prompt、prefix、completion")
			return
		}
	}
	if output {
		if in.Sample == nil {
			fail(c, http.StatusBadRequest, "试运行 prefix 或 completion 需要 sample")
			return
		}
		if in.Sample.Retries < 0 || in.Sample.Retries > 2 {
			fail(c, http.StatusBadRequest, "sample.retries 需要在 0 到 2 之间")
			return
		}
		for _, h := range in.Hooks {
			if h == plugin.HookPrefix && !in.Sample.Stream {
				fail(c, http.StatusBadRequest, "prefix 只用于流式回复,请把 sample.stream 设为 true")
				return
			}
		}
	}
	switch in.Protocol {
	case plugin.ProtoChat, plugin.ProtoResponses, plugin.ProtoAnthropic, plugin.ProtoGemini:
	default:
		fail(c, http.StatusBadRequest, "protocol 需要是 openai-chat、responses、anthropic 或 gemini")
		return
	}
	var doc map[string]any
	if json.Unmarshal(in.Body, &doc) != nil || doc == nil {
		fail(c, http.StatusBadRequest, "示例请求需要是 JSON 对象")
		return
	}
	model := in.Model
	if model == "" {
		model, _ = doc["model"].(string)
	}
	if model == "" {
		model = "test-model"
	}
	scope := plugin.Scope{KeyID: in.KeyID, Model: model, Protocol: in.Protocol}
	if len(in.Match.Groups) > 0 {
		scope.GroupID = in.Match.Groups[0] // 输出类钩子只有选出分组之后才运行,试运行按范围里的第一个分组算
	}
	mgr := a.plugins
	if strings.TrimSpace(in.Source) != "" {
		var err error
		if mgr, err = a.plugins.Isolated(in.Source, 0, "试运行", in.Config, in.Match); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	c.JSON(http.StatusOK, mgr.DryRun(c.Request.Context(), scope, in.Stream, in.Body, in.Hooks, in.Sample))
}
