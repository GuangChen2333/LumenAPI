package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/auth"
	"github.com/lumenapi/lumenapi/internal/upstream"
)

func (a *API) overview(c *gin.Context) {
	u := currentUser(c)
	daily, err := a.st.DailyCost(c.Request.Context(), u.ID, 14, a.loc)
	if err != nil {
		serverError(c, err)
		return
	}
	stats, err := a.st.TodayServiceStats(c.Request.Context(), u.ID, a.loc)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"daily":          daily,
		"today_requests": stats.Requests, "avg_ttft_ms": stats.TTFTMS, "avg_tps": stats.TPS,
	})
}

// publicUpstream 是普通用户选择上游时能看到的信息:不含地址、密钥和余额。
type publicUpstream struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Multiplier float64  `json:"multiplier"`
	Status     string   `json:"status"`
	Uptime     float64  `json:"uptime"`
	TTFTMS     *float64 `json:"ttft_ms"`
	TPS        *float64 `json:"tps"`
	Models     []string `json:"models"`
}

func (a *API) listPublicUpstreams(c *gin.Context) {
	now := time.Now().In(a.loc)
	out := []publicUpstream{}
	for _, e := range a.sched.Entries() {
		if !e.Enabled {
			continue
		}
		out = append(out, publicUpstream{
			ID: e.ID, Name: e.Label, Multiplier: upstream.Multiplier(e.Upstream, now), Status: e.Status,
			Uptime: e.Uptime, TTFTMS: e.TTFTMS, TPS: e.TPS, Models: e.ModelNames(),
		})
	}
	c.JSON(http.StatusOK, out)
}

func (a *API) listKeys(c *gin.Context) {
	keys, err := a.st.ListKeys(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, keys)
}

func (a *API) createKey(c *gin.Context) {
	var in struct {
		Name        string  `json:"name"`
		UpstreamIDs []int64 `json:"upstream_ids"`
	}
	_ = c.ShouldBindJSON(&in)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "新密钥"
	}
	k, err := a.st.CreateKey(c.Request.Context(), currentUser(c).ID, name, auth.NewAPIKey(), in.UpstreamIDs)
	if err != nil {
		serverError(c, err)
		return
	}
	a.plugins.Emit("key.created", map[string]any{"id": k.ID, "name": k.Name})
	c.JSON(http.StatusCreated, k)
}

func (a *API) patchKey(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var in struct {
		Enabled     *bool    `json:"enabled"`
		UpstreamIDs *[]int64 `json:"upstream_ids"`
	}
	if c.ShouldBindJSON(&in) != nil || (in.Enabled == nil && in.UpstreamIDs == nil) {
		fail(c, http.StatusBadRequest, "请求格式错误")
		return
	}
	ctx, uid := c.Request.Context(), currentUser(c).ID
	if in.Enabled != nil {
		if err := a.st.SetKeyEnabled(ctx, uid, id, *in.Enabled); err != nil {
			serverError(c, err)
			return
		}
	}
	if in.UpstreamIDs != nil {
		if err := a.st.SetKeyRoutes(ctx, uid, id, *in.UpstreamIDs); err != nil {
			serverError(c, err)
			return
		}
	}
	c.Status(http.StatusNoContent)
}

func (a *API) deleteKey(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := a.st.DeleteKey(c.Request.Context(), currentUser(c).ID, id); err != nil {
		serverError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func page(c *gin.Context) (limit, offset int) {
	limit = 20
	if n, err := strconv.Atoi(c.Query("size")); err == nil && n > 0 && n <= 100 {
		limit = n
	}
	if n, err := strconv.Atoi(c.Query("page")); err == nil && n > 1 {
		offset = (n - 1) * limit
	}
	return
}

// usage 返回用量明细。
func (a *API) usage(c *gin.Context) {
	limit, offset := page(c)
	items, total, err := a.st.ListUsage(c.Request.Context(), currentUser(c).ID, limit, offset)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}
