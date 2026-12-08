package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/auth"
	"github.com/lumenapi/lumenapi/internal/plugin"
	"github.com/lumenapi/lumenapi/internal/pricing"
	"github.com/lumenapi/lumenapi/internal/scheduler"
	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/upstream"
)

// API 是面向前端的管理接口,路径统一在 /api 下。
type API struct {
	st      *store.Store
	signer  *auth.Signer
	sched   *scheduler.Scheduler
	monitor *upstream.Monitor
	pricing *pricing.Client
	plugins *plugin.Manager
	loc     *time.Location
}

func New(st *store.Store, signer *auth.Signer, sched *scheduler.Scheduler, monitor *upstream.Monitor, prices *pricing.Client, plugins *plugin.Manager, loc *time.Location) *API {
	return &API{st: st, signer: signer, sched: sched, monitor: monitor, pricing: prices, plugins: plugins, loc: loc}
}

func (a *API) Register(r *gin.Engine) {
	g := r.Group("/api")
	g.POST("/auth/login", a.login)

	user := g.Group("", a.requireUser)
	user.GET("/me", a.me)
	user.GET("/overview", a.overview)
	user.GET("/upstreams", a.listPublicUpstreams)
	user.GET("/keys", a.listKeys)
	user.POST("/keys", a.createKey)
	user.PATCH("/keys/:id", a.patchKey)
	user.DELETE("/keys/:id", a.deleteKey)
	user.GET("/usage", a.usage)

	admin := user.Group("/admin")
	admin.GET("/channels", a.listChannels)
	admin.POST("/channels", a.createChannel)
	admin.PUT("/channels/:id", a.updateChannel)
	admin.DELETE("/channels/:id", a.deleteChannel)
	admin.POST("/channels/:id/refresh", a.refreshChannel)
	admin.POST("/channels/:id/groups", a.createGroup)
	admin.PUT("/groups/:id", a.updateGroup)
	admin.DELETE("/groups/:id", a.deleteGroup)
	admin.POST("/groups/:id/refresh", a.refreshGroup)
	admin.POST("/channels/test-script", a.testScript)
	admin.POST("/channels/detect", a.detectUpstream)
	admin.GET("/priority", a.getPriority)
	admin.PUT("/priority", a.putPriority)
	admin.POST("/priority/schedules", a.createSchedule)
	admin.PUT("/priority/schedules/:id", a.updateSchedule)
	admin.DELETE("/priority/schedules/:id", a.deleteSchedule)
	admin.GET("/prices", a.listPrices)
	admin.POST("/prices/sync", a.syncPrices)
	admin.PUT("/prices", a.putPrice)
	admin.DELETE("/prices", a.deletePrice)
	admin.GET("/plugins", a.listPlugins)
	admin.POST("/plugins", a.createPlugin)
	admin.POST("/plugins/test", a.testPlugins)
	admin.PUT("/plugins/order", a.orderPlugins)
	admin.PUT("/plugins/:id", a.updatePlugin)
	admin.PUT("/plugins/:id/config", a.updatePluginConfig)
	admin.DELETE("/plugins/:id", a.deletePlugin)
	admin.GET("/plugins/:id/logs", a.pluginLogs)
	admin.DELETE("/plugins/:id/logs", a.clearPluginLogs)
	admin.GET("/plugins/:id/kv", a.pluginKV)
	admin.DELETE("/plugins/:id/kv", a.clearPluginKV)
}

func fail(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

func serverError(c *gin.Context, err error) {
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "不存在")
		return
	}
	_ = c.Error(err)
	fail(c, http.StatusInternalServerError, "服务器内部错误")
}

func (a *API) requireUser(c *gin.Context) {
	h := c.GetHeader("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	id, err := a.signer.Parse(strings.TrimSpace(h[7:]))
	if err != nil {
		fail(c, http.StatusUnauthorized, "登录已过期")
		return
	}
	u, err := a.st.UserByID(c.Request.Context(), id)
	if err != nil {
		fail(c, http.StatusUnauthorized, "账号不可用")
		return
	}
	c.Set("user", u)
}

func currentUser(c *gin.Context) *store.User { return c.MustGet("user").(*store.User) }

func pathID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "id 无效")
		return 0, false
	}
	return id, true
}
