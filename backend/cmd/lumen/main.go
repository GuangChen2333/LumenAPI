package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lumenapi/lumenapi/internal/api"
	"github.com/lumenapi/lumenapi/internal/auth"
	"github.com/lumenapi/lumenapi/internal/config"
	"github.com/lumenapi/lumenapi/internal/gateway"
	"github.com/lumenapi/lumenapi/internal/plugin"
	"github.com/lumenapi/lumenapi/internal/pricing"
	"github.com/lumenapi/lumenapi/internal/scheduler"
	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/upstream"
	"github.com/lumenapi/lumenapi/internal/web"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := bootstrapUser(ctx, st, cfg); err != nil {
		return err
	}

	plugins := plugin.NewManager(st)
	if err := plugins.Reload(ctx); err != nil {
		return err
	}
	go plugins.Run(ctx)

	sched := scheduler.New(st, cfg.Location)
	if err := sched.Reload(ctx); err != nil {
		return err
	}
	sched.Notify = plugins.Emit // 首次加载已完成,之后的状态变化才通知插件
	monitor := upstream.NewMonitor(st, cfg.ProbeInterval, func() { _ = sched.Reload(context.Background()) })
	go monitor.Run(ctx)
	go sched.Run(ctx, 15*time.Second) // 被动统计来自真实请求,定期刷新调度所用的状态

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	api.New(st, auth.NewSigner(cfg.JWTSecret), sched, monitor, pricing.NewClient(), plugins, cfg.Location).Register(r)
	gateway.New(st, sched, plugins, cfg.Location).Register(r)
	r.NoRoute(web.Handler())

	srv := &http.Server{Addr: cfg.Addr, Handler: r, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("LumenAPI 监听 %s", cfg.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// bootstrapUser 在还没有账号且配置了账号密码时创建唯一的登录账号。
func bootstrapUser(ctx context.Context, st *store.Store, cfg *config.Config) error {
	has, err := st.HasUser(ctx)
	if err != nil || has {
		return err
	}
	if cfg.AdminEmail == "" || cfg.AdminPassword == "" {
		log.Print("还没有登录账号:请设置 LUMEN_ADMIN_EMAIL 和 LUMEN_ADMIN_PASSWORD 后重启")
		return nil
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	if err := st.CreateUser(ctx, strings.ToLower(cfg.AdminEmail), hash); err != nil {
		return err
	}
	log.Printf("已创建账号 %s", cfg.AdminEmail)
	return nil
}
