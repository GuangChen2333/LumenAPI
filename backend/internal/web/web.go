// Package web 把构建好的前端嵌入二进制,并作为单页应用提供服务。
package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

//go:embed all:dist
var assets embed.FS

// Handler 用作 NoRoute 处理器:存在的静态文件直接返回,其余前端路由回退到 index.html。
// 以 /api 和 /v1 开头的未知路径返回 JSON 404,不会被当作前端页面。
func Handler() gin.HandlerFunc {
	dist, _ := fs.Sub(assets, "dist")
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/v1") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		name := strings.TrimPrefix(path.Clean(p), "/")
		if name == "" {
			name = "index.html"
		}
		if _, err := fs.Stat(dist, name); err != nil {
			name = "index.html"
		}
		if _, err := fs.Stat(dist, name); err != nil {
			c.String(http.StatusNotFound, "前端还没有构建,请先运行 make build")
			return
		}
		data, err := fs.ReadFile(dist, name)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			c.Header("Cache-Control", "public, max-age=31536000, immutable") // 文件名带内容哈希
		} else {
			c.Header("Cache-Control", "no-cache") // 入口页必须每次校验,否则更新后用户拿到旧的资源引用
		}
		c.Data(http.StatusOK, contentType(name), data)
	}
}

func contentType(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}
