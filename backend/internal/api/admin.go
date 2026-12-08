package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/pricing"
	"github.com/lumenapi/lumenapi/internal/scheduler"
	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/timewin"
	"github.com/lumenapi/lumenapi/internal/upstream"
)

type probeView struct {
	Uptime    float64    `json:"uptime"`
	LatencyMS int        `json:"latency_ms"`
	LastAt    *time.Time `json:"last_at"`
	History   []bool     `json:"history"`
	// 最近记录的平均首字时间(毫秒)与生成速度(token/秒)
	TTFTMS *float64 `json:"ttft_ms"`
	TPS    *float64 `json:"tps"`
	// Mode 是 active(主动探测)或 passive(只依据真实请求)
	Mode string `json:"mode"`
}

type upstreamView struct {
	*store.Upstream
	KeyHint string    `json:"key_hint"`
	Status  string    `json:"status"`
	Probe   probeView `json:"probe"`
}

func probeMode(active bool) string {
	if active {
		return "active"
	}
	return "passive"
}

func viewOf(e scheduler.Entry) upstreamView {
	hint := ""
	if k := e.APIKey; len(k) > 8 {
		hint = k[:4] + "…" + k[len(k)-4:]
	}
	return upstreamView{
		Upstream: e.Upstream, KeyHint: hint, Status: e.Status,
		Probe: probeView{Uptime: e.Uptime, LatencyMS: e.LatencyMS, LastAt: e.LastProbe, History: e.History, TTFTMS: e.TTFTMS, TPS: e.TPS, Mode: probeMode(e.ActiveProbe)},
	}
}

func (a *API) reload(ctx context.Context) { _ = a.sched.Reload(ctx) }

// channelView 是渠道和它下面的分组。
type channelView struct {
	*store.Channel
	Groups []upstreamView `json:"groups"`
}

func (a *API) channelViews(ctx context.Context) ([]channelView, error) {
	chans, err := a.st.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	byChannel := map[int64][]upstreamView{}
	for _, e := range a.sched.Entries() {
		byChannel[e.ChannelID] = append(byChannel[e.ChannelID], viewOf(e))
	}
	out := make([]channelView, 0, len(chans))
	for _, c := range chans {
		groups := byChannel[c.ID]
		if groups == nil {
			groups = []upstreamView{}
		}
		sort.Slice(groups, func(i, j int) bool { return groups[i].ID < groups[j].ID })
		out = append(out, channelView{Channel: c, Groups: groups})
	}
	return out, nil
}

func (a *API) respondChannel(c *gin.Context, id int64, status int) {
	views, err := a.channelViews(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	for _, v := range views {
		if v.ID == id {
			c.JSON(status, v)
			return
		}
	}
	c.Status(status)
}

func (a *API) listChannels(c *gin.Context) {
	out, err := a.channelViews(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// groupInput 是分组可编辑的字段。
type groupInput struct {
	Name           string             `json:"name"`
	APIKey         string             `json:"api_key"`
	FlatMultiplier float64            `json:"flat_multiplier"`
	DisabledModels []string           `json:"disabled_models"`
	ModelMap       map[string]string  `json:"model_map"`
	ActiveProbe    *bool              `json:"active_probe"`
	ProbeModel     string             `json:"probe_model"`
	RateMode       string             `json:"rate_mode"`
	Rates          []store.RateWindow `json:"rates"`
}

func (in *groupInput) valid(kind string, requireKey bool) string {
	switch {
	case strings.TrimSpace(in.Name) == "":
		return "请填写分组名称"
	case requireKey && strings.TrimSpace(in.APIKey) == "":
		return "请填写分组密钥"
	case in.FlatMultiplier < 0 || in.FlatMultiplier > 1000 || math.IsNaN(in.FlatMultiplier):
		return "倍率必须是 0 到 1000 之间的数字"
	case len(in.DisabledModels) > 5000 || utf8.RuneCountInString(in.ProbeModel) > 200:
		return "模型设置过长"
	case !validModelMap(in.ModelMap):
		return "模型别名无效:别名和目标都不能为空,且别名不能指向自己"
	case in.RateMode != "" && in.RateMode != "none" && in.RateMode != "manual" && in.RateMode != "auto":
		return "费率模式无效"
	case in.RateMode == "auto" && kind != "sub2api" && kind != "newapi":
		return "只有 sub2api 和 new-api 支持自动获取费率"
	}
	return ""
}

func validModelMap(m map[string]string) bool {
	if len(m) > 500 {
		return false
	}
	for alias, target := range m {
		alias, target = strings.TrimSpace(alias), strings.TrimSpace(target)
		if alias == "" || target == "" || alias == target || utf8.RuneCountInString(alias) > 200 || utf8.RuneCountInString(target) > 200 {
			return false
		}
	}
	return true
}

func (in *groupInput) toUpstream() *store.Upstream {
	modelMap := make(map[string]string, len(in.ModelMap))
	for alias, target := range in.ModelMap {
		modelMap[strings.TrimSpace(alias)] = strings.TrimSpace(target)
	}
	g := &store.Upstream{
		ModelMap: modelMap,
		Name:     strings.TrimSpace(in.Name), APIKey: strings.TrimSpace(in.APIKey), RateMode: in.RateMode, Rates: in.Rates,
		FlatMultiplier: in.FlatMultiplier, DisabledModels: in.DisabledModels, ProbeModel: strings.TrimSpace(in.ProbeModel),
	}
	if g.FlatMultiplier == 0 {
		g.FlatMultiplier = 1
	}
	g.ActiveProbe = in.ActiveProbe == nil || *in.ActiveProbe // 不填默认开启主动探测
	if g.RateMode == "" {
		g.RateMode = "none"
	}
	if g.Rates == nil || g.RateMode == "none" || g.RateMode == "auto" {
		g.Rates = []store.RateWindow{} // 自动模式的时段由后台抓取填入
	}
	return g
}

// channelInput 是渠道的字段。新建时必须带第一个分组。
type channelInput struct {
	Name           string      `json:"name"`
	Kind           string      `json:"kind"`
	BaseURL        string      `json:"base_url"`
	Website        string      `json:"website"`
	Note           string      `json:"note"`
	QuotaPerUnit   float64     `json:"quota_per_unit"`
	BalanceScript  string      `json:"balance_script"`
	BalanceGroupID *int64      `json:"balance_group_id"`
	Group          *groupInput `json:"group"`
	// new-api 账号的访问令牌和用户 ID,用来查账号余额(见 upstream.fetchNewAPIAccount)。
	// 令牌留空表示不修改,ClearAccountToken 表示清除。
	AccountToken      string `json:"account_token"`
	AccountUserID     string `json:"account_user_id"`
	ClearAccountToken bool   `json:"clear_account_token"`
}

// isWebURL 只接受 http(s) 链接,避免官网字段被用来注入 javascript: 之类的地址。
func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (in *channelInput) valid() string {
	switch {
	case strings.TrimSpace(in.Name) == "":
		return "请填写渠道名称"
	case in.Kind != "sub2api" && in.Kind != "newapi" && in.Kind != "custom":
		return "类型必须是 sub2api、newapi 或 custom"
	case !strings.HasPrefix(in.BaseURL, "http://") && !strings.HasPrefix(in.BaseURL, "https://"):
		return "渠道地址需以 http:// 或 https:// 开头"
	case in.Website != "" && !isWebURL(strings.TrimSpace(in.Website)):
		return "官网需以 http:// 或 https:// 开头"
	case utf8.RuneCountInString(in.Note) > 500:
		return "备注不能超过 500 字"
	case len(in.AccountToken) > 500 || strings.ContainsAny(in.AccountToken, "\r\n"):
		return "账号令牌无效"
	case !isDigits(strings.TrimSpace(in.AccountUserID)) || len(strings.TrimSpace(in.AccountUserID)) > 12:
		return "用户 ID 必须是数字"
	}
	if in.Kind == "custom" && strings.TrimSpace(in.BalanceScript) != "" {
		if _, err := upstream.CompileScript(in.BalanceScript); err != nil {
			return "额度脚本有误:" + err.Error()
		}
	}
	return ""
}

func (in *channelInput) toChannel() *store.Channel {
	c := &store.Channel{
		Name: strings.TrimSpace(in.Name), Kind: in.Kind, BaseURL: upstream.Root(in.BaseURL), // 地址统一存成不带斜杠和 /v1 的形式,实际前缀由探测决定
		Website: strings.TrimSpace(in.Website), Note: strings.TrimSpace(in.Note), BalanceScript: in.BalanceScript,
		QuotaPerUnit: in.QuotaPerUnit, BalanceGroupID: in.BalanceGroupID,
	}
	if c.QuotaPerUnit <= 0 {
		c.QuotaPerUnit = 500000
	}
	if in.Kind == "newapi" {
		c.AccountToken, c.AccountUserID, c.ClearAccountToken = strings.TrimSpace(in.AccountToken), strings.TrimSpace(in.AccountUserID), in.ClearAccountToken
	} else {
		c.ClearAccountToken = true // 账号令牌只对 new-api 有意义,换成别的类型时不留着
	}
	return c
}

// isDigits 判断 s 是否全是数字;空串也算(没有填)。
func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *API) createChannel(c *gin.Context) {
	var in channelInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	// 添加之后要做完整刷新(探测、余额、价格同步),可能要几十秒。浏览器等不及断开时,
	// 不能把这些半途取消,否则模型、状态和价格都会缺。
	ctx := context.WithoutCancel(c.Request.Context())
	if msg := in.valid(); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	if in.Group == nil {
		fail(c, http.StatusBadRequest, "渠道至少需要一个分组")
		return
	}
	if msg := in.Group.valid(in.Kind, true); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	ch, err := a.st.CreateChannel(ctx, in.toChannel(), in.Group.toUpstream())
	if err != nil {
		serverError(c, err)
		return
	}
	for _, id := range ch.Groups {
		a.monitor.Refresh(ctx, id) // 立即探测一次并抓取余额
	}
	a.reload(ctx)
	a.autoSyncPrices(ctx)
	a.respondChannel(c, ch.ID, http.StatusCreated)
}

func (a *API) updateChannel(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var in channelInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if msg := in.valid(); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	ch := in.toChannel()
	ch.ID = id
	if _, err := a.st.UpdateChannel(c.Request.Context(), ch); err != nil {
		serverError(c, err)
		return
	}
	a.monitor.RefreshBalance(c.Request.Context(), id)
	a.reload(c.Request.Context())
	a.respondChannel(c, id, http.StatusOK)
}

func (a *API) deleteChannel(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := a.st.DeleteChannel(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	a.reload(c.Request.Context())
	c.Status(http.StatusNoContent)
}

func (a *API) refreshChannel(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	ch, err := a.st.GetChannel(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	for _, gid := range ch.Groups {
		a.monitor.Refresh(c.Request.Context(), gid)
	}
	a.reload(c.Request.Context())
	a.respondChannel(c, id, http.StatusOK)
}

func (a *API) createGroup(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	ch, err := a.st.GetChannel(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	var in groupInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if msg := in.valid(ch.Kind, true); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	// 添加之后要做完整刷新(探测、余额、价格同步),可能要几十秒。浏览器等不及断开时,
	// 不能把这些半途取消,否则模型、状态和价格都会缺。
	ctx := context.WithoutCancel(c.Request.Context())
	g, err := a.st.CreateGroup(ctx, id, in.toUpstream())
	if err != nil {
		serverError(c, err)
		return
	}
	a.monitor.Refresh(ctx, g.ID)
	a.reload(ctx)
	a.autoSyncPrices(ctx)
	a.respondChannel(c, id, http.StatusCreated)
}

func (a *API) updateGroup(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	cur, err := a.st.GetUpstream(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	var in groupInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if msg := in.valid(cur.Kind, false); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	g := in.toUpstream()
	g.ID = id
	if _, err := a.st.UpdateGroup(c.Request.Context(), g, g.APIKey); err != nil {
		serverError(c, err)
		return
	}
	if g.RateMode == "auto" {
		a.monitor.RefreshRates(c.Request.Context(), id) // 编辑后立即重新获取自动费率
	}
	a.reload(c.Request.Context())
	a.respondChannel(c, cur.ChannelID, http.StatusOK)
}

func (a *API) deleteGroup(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := a.st.DeleteGroup(c.Request.Context(), id); errors.Is(err, store.ErrChannelNeedsGroup) {
		fail(c, http.StatusBadRequest, "渠道至少需要一个分组,要移除它请直接删除渠道")
		return
	} else if err != nil {
		serverError(c, err)
		return
	}
	a.reload(c.Request.Context())
	c.Status(http.StatusNoContent)
}

func (a *API) refreshGroup(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	cur, err := a.st.GetUpstream(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	a.monitor.Refresh(c.Request.Context(), id)
	a.reload(c.Request.Context())
	a.respondChannel(c, cur.ChannelID, http.StatusOK)
}

type tierItem struct {
	UpstreamID int64    `json:"upstream_id"`
	Name       string   `json:"name"`
	Weight     int      `json:"weight"`
	Enabled    bool     `json:"enabled"`
	Status     string   `json:"status"`
	Uptime     float64  `json:"uptime"`
	Models     []string `json:"models"`
}

// tiersOf 把运行时的上游按档位分组。sc 为 nil 时用默认排序,否则用分时方案里的设置;
// 方案建好之后才添加的上游不在方案里,放到最后一档,保存时一并写入。
func (a *API) tiersOf(sc *store.Schedule) [][]tierItem {
	type row struct {
		e       scheduler.Entry
		tier    int
		weight  int
		enabled bool
	}
	routes := map[int64]store.ScheduleRoute{}
	maxTier := 0
	if sc != nil {
		for _, r := range sc.Routes {
			routes[r.UpstreamID] = r
			maxTier = max(maxTier, r.Tier)
		}
	}
	var rows []row
	for _, e := range a.sched.Entries() {
		r := row{e: e, tier: e.Tier, weight: e.Weight, enabled: e.Enabled}
		if sc != nil {
			if sr, ok := routes[e.ID]; ok {
				r.tier, r.weight, r.enabled = sr.Tier, sr.Weight, sr.Enabled
			} else {
				r.tier = maxTier + 1
			}
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].tier < rows[j].tier })

	tiers := [][]tierItem{}
	last := -1
	for _, r := range rows {
		if r.tier != last {
			tiers = append(tiers, []tierItem{})
			last = r.tier
		}
		models := r.e.ModelNames()
		if models == nil {
			models = []string{}
		}
		k := len(tiers) - 1
		tiers[k] = append(tiers[k], tierItem{UpstreamID: r.e.ID, Name: r.e.Label, Weight: r.weight, Enabled: r.enabled, Status: r.e.Status, Uptime: r.e.Uptime, Models: models})
	}
	return tiers
}

type scheduleView struct {
	ID      int64        `json:"id"`
	Name    string       `json:"name"`
	Start   string       `json:"start"`
	End     string       `json:"end"`
	Enabled bool         `json:"enabled"`
	Tiers   [][]tierItem `json:"tiers"`
}

// sendPriority 返回默认排序、所有分时方案和此刻生效的方案。
func (a *API) sendPriority(c *gin.Context, status int) {
	schedules, err := a.st.ListSchedules(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	views := make([]scheduleView, 0, len(schedules))
	for i := range schedules {
		sc := &schedules[i]
		views = append(views, scheduleView{ID: sc.ID, Name: sc.Name, Start: sc.Start, End: sc.End, Enabled: sc.Enabled, Tiers: a.tiersOf(sc)})
	}
	c.JSON(status, gin.H{"tiers": a.tiersOf(nil), "schedules": views, "active_schedule_id": a.sched.ActiveSchedule()})
}

func (a *API) getPriority(c *gin.Context) { a.sendPriority(c, http.StatusOK) }

func (a *API) putPriority(c *gin.Context) {
	var in struct {
		Tiers [][]store.Route `json:"tiers"`
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := a.st.SetPriority(c.Request.Context(), in.Tiers); err != nil {
		serverError(c, err)
		return
	}
	a.reload(c.Request.Context())
	a.sendPriority(c, http.StatusOK)
}

const maxSchedules = 12

type scheduleInput struct {
	Name    string          `json:"name"`
	Start   string          `json:"start"`
	End     string          `json:"end"`
	Enabled *bool           `json:"enabled"`
	Tiers   [][]store.Route `json:"tiers"`
}

func (in *scheduleInput) valid() string {
	name := strings.TrimSpace(in.Name)
	switch {
	case name == "" || utf8.RuneCountInString(name) > 30:
		return "请填写 1 到 30 字的方案名称"
	case !timewin.Valid(in.Start, in.End):
		return "时间格式应为 HH:MM"
	case in.Start == in.End:
		return "开始和结束时间不能相同(全天请直接用默认排序)"
	}
	return ""
}

func (a *API) createSchedule(c *gin.Context) {
	var in scheduleInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if msg := in.valid(); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	existing, err := a.st.ListSchedules(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	if len(existing) >= maxSchedules {
		fail(c, http.StatusBadRequest, fmt.Sprintf("最多创建 %d 个分时方案", maxSchedules))
		return
	}
	if _, err := a.st.CreateSchedule(c.Request.Context(), strings.TrimSpace(in.Name), in.Start, in.End); err != nil {
		serverError(c, err)
		return
	}
	a.reload(c.Request.Context())
	a.sendPriority(c, http.StatusCreated)
}

func (a *API) updateSchedule(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var in scheduleInput
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if msg := in.valid(); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
	if err := a.st.UpdateSchedule(c.Request.Context(), id, strings.TrimSpace(in.Name), in.Start, in.End, enabled); err != nil {
		serverError(c, err)
		return
	}
	if in.Tiers != nil {
		if err := a.st.SetScheduleRoutes(c.Request.Context(), id, in.Tiers); err != nil {
			serverError(c, err)
			return
		}
	}
	a.reload(c.Request.Context())
	a.sendPriority(c, http.StatusOK)
}

func (a *API) deleteSchedule(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := a.st.DeleteSchedule(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	a.reload(c.Request.Context())
	a.sendPriority(c, http.StatusOK)
}

func (a *API) listPrices(c *gin.Context) {
	prices, err := a.st.ListPrices(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, prices)
}

func (a *API) putPrice(c *gin.Context) {
	var in store.Price
	if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.Model) == "" || in.InputPerM < 0 || in.OutPerM < 0 {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	in.Model = strings.TrimSpace(in.Model)
	if err := a.st.SetPrice(c.Request.Context(), in); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, in)
}

func (a *API) deletePrice(c *gin.Context) {
	model := c.Query("model")
	if model == "" {
		fail(c, http.StatusBadRequest, "缺少 model")
		return
	}
	if err := a.st.DeletePrice(c.Request.Context(), model); err != nil {
		serverError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// testScript 试运行额度脚本,不保存任何内容。编辑已有上游时,密钥留空则使用已保存的密钥。
func (a *API) testScript(c *gin.Context) {
	var in struct {
		GroupID int64  `json:"group_id"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
		Script  string `json:"balance_script"`
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	if in.APIKey == "" && in.GroupID > 0 {
		if u, err := a.st.GetUpstream(c.Request.Context(), in.GroupID); err == nil {
			in.APIKey = u.APIKey
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	run, err := upstream.RunBalanceScript(ctx, in.Script, upstream.Root(in.BaseURL), strings.TrimSpace(in.APIKey))
	logs := run.Logs
	if logs == nil {
		logs = []string{}
	}
	out := gin.H{"ok": err == nil, "logs": logs, "duration_ms": run.Duration.Milliseconds()}
	if err != nil {
		out["error"] = err.Error()
	} else {
		out["remaining"], out["unlimited"] = run.Balance.Remaining, run.Balance.Unlimited
	}
	c.JSON(http.StatusOK, out)
}

// priceSyncReport 是一次价格同步的结果。
type priceSyncReport struct {
	Models        int      `json:"models"`
	Synced        int      `json:"synced"`
	SkippedManual []string `json:"skipped_manual"`
	Unmatched     []string `json:"unmatched"`
}

// syncPrices 从 models.dev 同步上游现有模型的官方价格。手动定价过的模型保持不变。
func (a *API) syncPrices(c *gin.Context) {
	report, err := a.syncOfficialPrices(c.Request.Context())
	if err != nil {
		fail(c, http.StatusBadGateway, err.Error())
		return
	}
	c.JSON(http.StatusOK, report)
}

// autoSyncPrices 在新增分组后同步价格,让新模型马上有官方价。
// 价格只影响统计,models.dev 访问失败不应该让添加分组失败,所以只记日志。
func (a *API) autoSyncPrices(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := a.syncOfficialPrices(ctx); err != nil {
		log.Printf("同步官方价格失败:%v", err)
	}
}

func (a *API) syncOfficialPrices(ctx context.Context) (*priceSyncReport, error) {
	official, err := a.pricing.Load(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, e := range a.sched.Entries() {
		for _, m := range e.Models {
			seen[m] = true
		}
	}
	models := make([]string, 0, len(seen))
	for m := range seen {
		models = append(models, m)
	}
	sort.Strings(models)

	synced, skipped, unmatched := 0, []string{}, []string{}
	for _, m := range models {
		p, ok := pricing.Find(official, m)
		if !ok {
			unmatched = append(unmatched, m)
			continue
		}
		wrote, err := a.st.SyncPrice(ctx, store.Price{Model: m, InputPerM: p.Input, OutPerM: p.Output, CacheReadPerM: p.CacheRead, CacheWritePerM: p.CacheWrite})
		if err != nil {
			return nil, err
		}
		if wrote {
			synced++
		} else {
			skipped = append(skipped, m)
		}
	}
	return &priceSyncReport{Models: len(models), Synced: synced, SkippedManual: skipped, Unmatched: unmatched}, nil
}

// detectUpstream 探测一个地址:确定实际的接口前缀并列出模型。添加上游时用它让管理员勾选要启用的模型。
// 编辑已有上游时,密钥留空则使用已保存的密钥。
func (a *API) detectUpstream(c *gin.Context) {
	var in struct {
		GroupID int64  `json:"group_id"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	if c.ShouldBindJSON(&in) != nil || !isWebURL(strings.TrimSpace(in.BaseURL)) {
		fail(c, http.StatusBadRequest, "请先填写以 http:// 或 https:// 开头的上游地址")
		return
	}
	key, prefix := strings.TrimSpace(in.APIKey), "/v1"
	if in.GroupID > 0 {
		if cur, err := a.st.GetUpstream(c.Request.Context(), in.GroupID); err == nil {
			if key == "" {
				key = cur.APIKey
			}
			if upstream.Root(cur.BaseURL) == upstream.Root(in.BaseURL) {
				prefix = cur.APIPrefix
			}
		}
	}
	if key == "" {
		fail(c, http.StatusBadRequest, "请先填写上游密钥")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	d := upstream.Discover(ctx, in.BaseURL, key, prefix)
	models := d.Models
	if models == nil {
		models = []string{}
	}
	c.JSON(http.StatusOK, gin.H{"ok": d.OK(), "error": d.Err, "base_url": d.Root, "prefix": d.Prefix, "endpoint": d.Root + d.Prefix, "models": models, "latency_ms": d.LatencyMS})
}
