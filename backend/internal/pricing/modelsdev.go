// Package pricing 从 models.dev 获取各模型的官方价格。
package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	apiURL   = "https://models.dev/api.json"
	cacheTTL = time.Hour
	maxBody  = 32 << 20
)

// Official 是一个模型的官方价格,单位美元/百万 token。缓存价为 nil 表示官方没有单独定价。
type Official struct {
	Input, Output         float64
	CacheRead, CacheWrite *float64
	Provider              string
}

// 价格以模型原厂为准;同名模型出现在多个服务商时,按这个顺序取第一个。
// 同一家的国际站(美元定价)排在国内站前面。不在这里的服务商大多是转售商,价格各不相同,
// 只在原厂没有这个模型时才用,并且按服务商名字排序,保证每次同步选出同一个价格。
var preferred = []string{
	"anthropic", "openai", "google", "xai", "deepseek", "mistral", "meta", "cohere",
	"zai", "zhipuai", "minimax", "minimax-cn", "xiaomi", "moonshotai", "alibaba", "alibaba-cn",
}

var official = func() map[string]bool {
	m := make(map[string]bool, len(preferred))
	for _, p := range preferred {
		m[p] = true
	}
	return m
}()

type Client struct {
	HTTP *http.Client
	URL  string

	mu      sync.Mutex
	cached  map[string]Official
	fetched time.Time
}

func NewClient() *Client {
	// 境外站点握手可能较慢,默认的 10 秒握手超时不够;沿用环境里的代理设置
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 30 * time.Second, ResponseHeaderTimeout: 30 * time.Second}
	return &Client{HTTP: &http.Client{Transport: transport, Timeout: 90 * time.Second}, URL: apiURL}
}

// Load 返回模型 ID → 官方价格,结果缓存一小时。
func (c *Client) Load(ctx context.Context) (map[string]Official, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && time.Since(c.fetched) < cacheTTL {
		return c.cached, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 models.dev:%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models.dev 返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil, errors.New("读取 models.dev 数据失败")
	}
	prices, err := parse(body)
	if err != nil {
		return nil, err
	}
	c.cached, c.fetched = prices, time.Now()
	return prices, nil
}

type cost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

func parse(body []byte) (map[string]Official, error) {
	var providers map[string]struct {
		Models map[string]struct {
			Cost *cost `json:"cost"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &providers); err != nil || len(providers) == 0 {
		return nil, errors.New("models.dev 数据格式无法识别")
	}
	out := map[string]Official{}
	add := func(provider string, id string, c *cost) {
		// 缺少输入或输出价、或两者都是 0(免费/非文本模型)的条目不采用
		if c == nil || c.Input == nil || c.Output == nil || (*c.Input == 0 && *c.Output == 0) {
			return
		}
		key := strings.ToLower(id)
		if _, exists := out[key]; exists {
			return
		}
		out[key] = Official{Input: *c.Input, Output: *c.Output, CacheRead: c.CacheRead, CacheWrite: c.CacheWrite, Provider: provider}
	}
	for _, p := range preferred { // 先放原厂,后放的同名条目不会覆盖
		for id, m := range providers[p].Models {
			add(p, id, m.Cost)
		}
	}
	rest := make([]string, 0, len(providers))
	for p := range providers {
		if !official[p] {
			rest = append(rest, p)
		}
	}
	sort.Strings(rest) // map 的遍历顺序是随机的,不排序的话同一份数据每次会选出不同服务商的价格
	for _, p := range rest {
		for id, m := range providers[p].Models {
			add(p, id, m.Cost)
		}
	}
	return out, nil
}

var dateSuffix = regexp.MustCompile(`-(\d{8}|\d{4}-\d{2}-\d{2})$`)

// Find 在官方价格里查找上游的模型 ID:先精确匹配,再去掉服务商前缀、日期后缀,最后把点换成横线再试。
// 任何一种写法能在原厂里找到就用原厂的价格;只有原厂都没有时,才用转售商的条目。
// (否则带点的 claude-opus-4.5 会先精确匹配到某个转售商,而不是原厂的 claude-opus-4-5。)
func Find(prices map[string]Official, model string) (Official, bool) {
	id := strings.ToLower(strings.TrimSpace(model))
	candidates := []string{id}
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		id = id[i+1:]
		candidates = append(candidates, id)
	}
	stripped := dateSuffix.ReplaceAllString(id, "")
	candidates = append(candidates, stripped, strings.ReplaceAll(stripped, ".", "-"), strings.ReplaceAll(stripped, "-", "."))
	var fallback *Official
	for _, c := range candidates {
		p, ok := prices[c]
		if !ok {
			continue
		}
		if official[p.Provider] {
			return p, true
		}
		if fallback == nil {
			fallback = &p
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return Official{}, false
}
