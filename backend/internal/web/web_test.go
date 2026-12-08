package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHandlerRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.NoRoute(Handler())
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	// 未构建前端时返回提示;构建后返回 index.html。两种情况下都不能是重定向
	for _, p := range []string{"/", "/overview", "/admin/upstreams"} {
		if w := get(p); w.Code == http.StatusMovedPermanently || w.Code == http.StatusFound {
			t.Errorf("%s redirected", p)
		}
	}
	for _, p := range []string{"/api/nope", "/v1/nope"} {
		if w := get(p); w.Code != http.StatusNotFound || w.Header().Get("Content-Type")[:16] != "application/json" {
			t.Errorf("%s: %d %s", p, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if cc := get("/overview").Header().Get("Cache-Control"); cc != "no-cache" && get("/overview").Code == http.StatusOK {
		t.Errorf("entry page must not be cached, got %q", cc)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/anything", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("POST should 404, got %d", w.Code)
	}
}
