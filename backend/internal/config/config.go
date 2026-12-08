package config

import (
	"os"
	"time"
)

type Config struct {
	Addr          string
	DatabaseURL   string
	JWTSecret     string
	AdminEmail    string
	AdminPassword string
	Location      *time.Location
	ProbeInterval time.Duration
}

// Load 从环境变量读取配置,未设置时使用本地开发默认值。
func Load() (*Config, error) {
	loc, err := time.LoadLocation(env("LUMEN_TZ", "Asia/Shanghai"))
	if err != nil {
		return nil, err
	}
	probe, err := time.ParseDuration(env("LUMEN_PROBE_INTERVAL", "1m"))
	if err != nil {
		return nil, err
	}
	return &Config{
		Addr:          env("LUMEN_ADDR", ":8080"),
		DatabaseURL:   env("LUMEN_DATABASE_URL", "postgres://sub2api:sub2api@localhost:5432/lumenapi?sslmode=disable"),
		JWTSecret:     env("LUMEN_JWT_SECRET", "dev-only-change-me"),
		AdminEmail:    os.Getenv("LUMEN_ADMIN_EMAIL"),
		AdminPassword: os.Getenv("LUMEN_ADMIN_PASSWORD"),
		Location:      loc,
		ProbeInterval: probe,
	}, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
