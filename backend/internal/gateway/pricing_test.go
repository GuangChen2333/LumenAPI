package gateway

import (
	"math"
	"testing"

	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/usage"
)

func TestParseRequest(t *testing.T) {
	if m, st := parseRequest("gemini", "/gemini-2.5-pro:streamGenerateContent", nil); m != "gemini-2.5-pro" || !st {
		t.Fatal(m, st)
	}
	if m, st := parseRequest("gemini", "/gemini-2.5-pro:generateContent", nil); m != "gemini-2.5-pro" || st {
		t.Fatal(m, st)
	}
	if m, st := parseRequest("anthropic", "", []byte(`{"model":"claude-sonnet-5-5","stream":true}`)); m != "claude-sonnet-5-5" || !st {
		t.Fatal(m, st)
	}
	if m, _ := parseRequest("openai-chat", "", []byte(`not json`)); m != "" {
		t.Fatal(m)
	}
}

func TestFailover(t *testing.T) {
	for status, want := range map[int]bool{200: false, 400: false, 404: false, 401: true, 402: true, 403: true, 429: true, 500: true, 502: true} {
		if got := failover(status); got != want {
			t.Errorf("%d: got %v", status, got)
		}
	}
}

func TestPriceCost(t *testing.T) {
	u := usage.Tokens{Input: 1000, Output: 500, CacheRead: 2000, CacheWrite: 100}
	p := &store.Price{InputPerM: 3, OutPerM: 15}
	// 缓存单价未设置时按输入单价计:(1000+2000+100)*3 + 500*15 = 16800 / 1e6
	if got := priceCost(p, u); math.Abs(got-0.0168) > 1e-9 {
		t.Fatalf("fallback %v", got)
	}
	read, write := 0.3, 3.75
	p.CacheReadPerM, p.CacheWritePerM = &read, &write
	// 1000*3 + 500*15 + 2000*0.3 + 100*3.75 = 11475 / 1e6
	if got := priceCost(p, u); math.Abs(got-0.011475) > 1e-9 {
		t.Fatalf("explicit %v", got)
	}
}

func TestStandardCost(t *testing.T) {
	u := usage.Tokens{Input: 1000, Output: 500}
	// 没有官方价:以单价为标准
	p := &store.Price{InputPerM: 3, OutPerM: 15}
	if got := standardCost(p, u); math.Abs(got-0.0105) > 1e-9 {
		t.Fatalf("no ref: %v", got)
	}
	// 有官方价:加价后的单价不影响标准消耗
	in, out := 2.0, 10.0
	p = &store.Price{InputPerM: 4, OutPerM: 20, RefInputPerM: &in, RefOutPerM: &out}
	if got := standardCost(p, u); math.Abs(got-0.007) > 1e-9 {
		t.Fatalf("with ref: %v", got)
	}
	if got := priceCost(p, u); math.Abs(got-0.014) > 1e-9 {
		t.Fatalf("charge price unaffected: %v", got)
	}
}
