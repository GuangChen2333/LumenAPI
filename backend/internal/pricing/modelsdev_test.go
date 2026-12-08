package pricing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const sample = `{
  "anthropic": {"models": {"claude-sonnet-5-5": {"cost": {"input": 2, "output": 10, "cache_read": 0.1, "cache_write": 2.5}}}},
  "openai":    {"models": {"gpt-5": {"cost": {"input": 1.25, "output": 10, "cache_read": 0.125}},
                           "gpt-image-2": {"cost": null},
                           "free-model": {"cost": {"input": 0, "output": 0}}}},
  "someproxy": {"models": {"claude-sonnet-5-5": {"cost": {"input": 9, "output": 99}},
                            "only-here": {"cost": {"input": 1, "output": 2}}}}
}`

func TestParsePrefersOfficialProvider(t *testing.T) {
	prices, err := parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	p := prices["claude-sonnet-5-5"]
	if p.Provider != "anthropic" || p.Input != 2 || *p.CacheWrite != 2.5 {
		t.Fatalf("official provider must win: %+v", p)
	}
	if _, ok := prices["gpt-image-2"]; ok {
		t.Error("null cost must be skipped")
	}
	if _, ok := prices["free-model"]; ok {
		t.Error("zero-priced entry must be skipped")
	}
	if p := prices["only-here"]; p.Provider != "someproxy" || p.CacheRead != nil {
		t.Errorf("fallback provider: %+v", p)
	}
}

func TestFind(t *testing.T) {
	prices, _ := parse([]byte(sample))
	for model, want := range map[string]bool{
		"claude-sonnet-5-5":            true,
		"Claude-Sonnet-5-5":            true,
		"anthropic/claude-sonnet-5-5":  true,
		"claude-sonnet-5-5-20260101":   true,
		"claude-sonnet-5-5-2026-01-01": true,
		"claude-sonnet-5.5":            true,
		"gpt-5":                        true,
		"gpt-5-mini":                   false,
		"unknown":                      false,
	} {
		if _, ok := Find(prices, model); ok != want {
			t.Errorf("%q: got %v want %v", model, ok, want)
		}
	}
}

func TestLoadCachesAndReportsErrors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(sample))
	}))
	defer srv.Close()
	c := NewClient()
	c.URL = srv.URL
	for i := 0; i < 3; i++ {
		if _, err := c.Load(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 fetch (cached), got %d", hits.Load())
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) }))
	defer bad.Close()
	c2 := NewClient()
	c2.URL = bad.URL
	if _, err := c2.Load(context.Background()); err == nil {
		t.Fatal("HTTP 500 must be an error")
	}
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("not json")) }))
	defer garbage.Close()
	c3 := NewClient()
	c3.URL = garbage.URL
	if _, err := c3.Load(context.Background()); err == nil {
		t.Fatal("garbage must be an error")
	}
}

// 不在原厂列表里的模型,在一堆转售商之间要选得固定:map 遍历是随机的,
// 没有排序时这个测试会在重复解析中很快出现不同的结果。
func TestParseFallbackProviderIsDeterministic(t *testing.T) {
	data := `{
	  "zeta":  {"models": {"some-model": {"cost": {"input": 3, "output": 30}}}},
	  "alpha": {"models": {"some-model": {"cost": {"input": 1, "output": 10}}}},
	  "mid":   {"models": {"some-model": {"cost": {"input": 2, "output": 20}}}},
	  "beta":  {"models": {"some-model": {"cost": {"input": 4, "output": 40}}}}
	}`
	for i := 0; i < 100; i++ {
		prices, err := parse([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		if p := prices["some-model"]; p.Provider != "alpha" || p.Input != 1 {
			t.Fatalf("run %d: first provider by name must win, got %+v", i, p)
		}
	}
}

func TestParseKnowsOriginalVendors(t *testing.T) {
	prices, err := parse([]byte(`{
	  "aaa-reseller": {"models": {"glm-5.3": {"cost": {"input": 0.1, "output": 0.2}}, "minimax-m4": {"cost": {"input": 0.1, "output": 0.2}}}},
	  "zhipuai":      {"models": {"glm-5.3": {"cost": {"input": 1.2, "output": 4.2}}}},
	  "zai":          {"models": {"glm-5.3": {"cost": {"input": 1.4, "output": 4.4}}}},
	  "minimax":      {"models": {"minimax-m4": {"cost": {"input": 0.6, "output": 2.3}}}},
	  "xiaomi":       {"models": {"mimo-v2.6-pro": {"cost": {"input": 0.435, "output": 0.87}}}},
	  "aaa-other":    {"models": {"mimo-v2.6-pro": {"cost": {"input": 0.1, "output": 0.2}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]string{"glm-5.3": "zai", "minimax-m4": "minimax", "mimo-v2.6-pro": "xiaomi"} {
		if got := prices[model].Provider; got != want {
			t.Errorf("%s: want the original vendor %s, got %s", model, want, got)
		}
	}
}

func TestFindPrefersOriginalVendorOverResellerExactMatch(t *testing.T) {
	prices, err := parse([]byte(`{
	  "anthropic": {"models": {"claude-opus-4-5": {"cost": {"input": 5, "output": 25}}}},
	  "reseller":  {"models": {"claude-opus-4.5": {"cost": {"input": 9, "output": 99}}, "reseller-only": {"cost": {"input": 1, "output": 2}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	// 带点的写法在转售商那里是精确匹配,但原厂只有带横线的写法:要用原厂的
	if p, ok := Find(prices, "claude-opus-4.5"); !ok || p.Provider != "anthropic" || p.Input != 5 {
		t.Fatalf("original vendor must win over an exact reseller match: %+v %v", p, ok)
	}
	// 原厂都没有时才用转售商
	if p, ok := Find(prices, "reseller-only"); !ok || p.Provider != "reseller" {
		t.Fatalf("fallback to the reseller: %+v %v", p, ok)
	}
}
