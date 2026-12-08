package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/timewin"
)

// HTTPClient 供探测与余额请求使用,网关转发使用独立的无总超时客户端。
var HTTPClient = &http.Client{Timeout: 15 * time.Second}

// HTTPClientNoTimeout 用于流式探测,总时限由请求的 context 控制。
var HTTPClientNoTimeout = &http.Client{}

// Root 去掉用户填写的 base_url 末尾的斜杠和 /v1,后续拼接完整路径。
func Root(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	return strings.TrimSuffix(base, "/v1")
}

func get(ctx context.Context, rawURL, apiKey string) (int, []byte, error) {
	return getWithHeaders(ctx, rawURL, apiKey, nil)
}

// getWithHeaders 与 get 相同,可以多带几个请求头。
func getWithHeaders(ctx context.Context, rawURL, apiKey string, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, body, err
}

// Endpoint 拼出上游的接口地址。path 以 /v1/ 开头;探测发现上游的接口不带 /v1 前缀时去掉它。
func Endpoint(u *store.Upstream, path string) string {
	if u.APIPrefix == "" && strings.HasPrefix(path, "/v1/") {
		path = path[len("/v1"):]
	}
	return Root(u.BaseURL) + path
}

// Discovery 是对一个地址的探测结果:确定实际可用的接口前缀,并拿到模型列表。
type Discovery struct {
	Root      string // 去掉末尾斜杠和 /v1 之后的地址
	Prefix    string // /v1 或空
	Models    []string
	LatencyMS int
	Err       string // 为空表示成功
}

func (d Discovery) OK() bool { return d.Err == "" }

// Discover 请求模型列表来判断接口前缀。用户填的地址可能带或不带 /v1、带不带斜杠,
// 所以先试 {root}/v1/models,再试 {root}/models,取第一个返回有效模型列表的。
// preferred 是上次探测的结果,优先尝试它以减少请求。
func Discover(ctx context.Context, base, apiKey, preferred string) Discovery {
	root := Root(base)
	order := []string{"/v1", ""}
	if preferred == "" {
		order = []string{"", "/v1"}
	}
	var failures []string
	for _, prefix := range order {
		start := time.Now()
		status, body, err := get(ctx, root+prefix+"/models", apiKey)
		ms := int(time.Since(start).Milliseconds())
		if err != nil {
			return Discovery{Root: root, Prefix: order[0], LatencyMS: ms, Err: "无法连接:" + simplify(err).Error()}
		}
		if status >= 200 && status < 300 {
			if models, ok := parseModels(body); ok {
				return Discovery{Root: root, Prefix: prefix, Models: models, LatencyMS: ms}
			}
			failures = append(failures, "返回的内容不是模型列表")
			continue
		}
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			failures = append([]string{"密钥无效或没有权限(HTTP " + strconv.Itoa(status) + ")"}, failures...)
		case http.StatusNotFound:
			failures = append(failures, "找不到模型列表接口(HTTP 404)")
		default:
			failures = append(failures, "上游返回 HTTP "+strconv.Itoa(status))
		}
	}
	return Discovery{Root: root, Prefix: order[0], Err: failures[0]}
}

func parseModels(body []byte) ([]string, bool) {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Data == nil {
		return nil, false
	}
	models := make([]string, 0, len(payload.Data))
	for _, m := range payload.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	return models, true
}

// Balance 是一次余额抓取的结果,金额单位为美元。
type Balance struct {
	Remaining float64
	Unlimited bool
}

// FetchBalance 读取剩余额度:sub2api 用 /v1/usage;new-api 配了账号令牌就用 /api/user/self 查账号余额,
// 否则用 /api/usage/token 查密钥自己的额度;自定义上游运行管理员写的脚本。
func FetchBalance(ctx context.Context, u *store.Upstream) (*Balance, error) {
	switch u.Kind {
	case "sub2api":
		return fetchSub2API(ctx, u)
	case "custom":
		if strings.TrimSpace(u.BalanceScript) == "" {
			return nil, errNoScript
		}
		run, err := RunBalanceScript(ctx, u.BalanceScript, Root(u.BaseURL), u.APIKey)
		if err != nil {
			return nil, err
		}
		return run.Balance, nil
	}
	return fetchNewAPI(ctx, u)
}

// errNoScript 表示自定义上游还没有配置额度脚本,这不是故障,监控会跳过它。
var errNoScript = errors.New("未配置额度脚本")

func fetchSub2API(ctx context.Context, u *store.Upstream) (*Balance, error) {
	status, body, err := get(ctx, Endpoint(u, "/v1/usage"), u.APIKey)
	if err != nil {
		return nil, errors.New("请求失败")
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return nil, errors.New("上游不支持余额查询")
	}
	if status < 200 || status >= 300 {
		return nil, errors.New("上游返回 HTTP " + http.StatusText(status))
	}
	var r struct {
		IsValid   *bool    `json:"isValid"`
		Remaining *float64 `json:"remaining"`
	}
	if json.Unmarshal(body, &r) != nil || r.IsValid == nil {
		return nil, errors.New("响应格式无法识别")
	}
	if !*r.IsValid {
		return nil, errors.New("密钥无效")
	}
	if r.Remaining == nil {
		return &Balance{Unlimited: true}, nil
	}
	return &Balance{Remaining: *r.Remaining}, nil
}

// fetchNewAPIAccount 用账号的访问令牌读账号余额(/api/user/self)。new-api 里所有令牌花的都是
// 这个账号的额度,所以这才是真实余额;密钥自己的额度(/api/usage/token)只是它的一个上限,
// 设为"无限额度"的令牌会被显示成不限额。旧版 new-api 要求随请求带上用户 ID(New-Api-User),
// 新版不需要,带上无害。
func fetchNewAPIAccount(ctx context.Context, u *store.Upstream) (*Balance, error) {
	parsed, err := url.Parse(Root(u.BaseURL))
	if err != nil {
		return nil, errors.New("上游地址无效")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/api/user/self"
	var extra map[string]string
	if id := strings.TrimSpace(u.AccountUserID); id != "" {
		extra = map[string]string{"New-Api-User": id}
	}
	status, body, err := getWithHeaders(ctx, parsed.String(), strings.TrimSpace(u.AccountToken), extra)
	if err != nil {
		return nil, errors.New("请求失败")
	}
	var r struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		Data    *struct {
			Quota *float64 `json:"quota"`
		} `json:"data"`
	}
	parsedJSON := json.Unmarshal(body, &r) == nil
	site := ""
	if parsedJSON {
		site = strings.TrimSpace(r.Message)
	}
	withSite := func(msg string) error {
		if site != "" {
			msg += ":" + site
		}
		return errors.New(msg)
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return nil, withSite("账号令牌无效或没有权限(HTTP " + strconv.Itoa(status) + ")")
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return nil, errors.New("上游不支持账号余额查询")
	case status < 200 || status >= 300:
		return nil, withSite("上游返回 HTTP " + strconv.Itoa(status))
	case !parsedJSON || r.Success == nil:
		return nil, errors.New("响应格式无法识别")
	case !*r.Success:
		return nil, withSite("账号令牌无效")
	case r.Data == nil || r.Data.Quota == nil:
		return nil, errors.New("响应格式无法识别")
	}
	per := u.QuotaPerUnit
	if per <= 0 {
		per = 500000
	}
	return &Balance{Remaining: *r.Data.Quota / per}, nil
}

func fetchNewAPI(ctx context.Context, u *store.Upstream) (*Balance, error) {
	if strings.TrimSpace(u.AccountToken) != "" {
		return fetchNewAPIAccount(ctx, u)
	}
	parsed, err := url.Parse(Root(u.BaseURL))
	if err != nil {
		return nil, errors.New("上游地址无效")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/api/usage/token"
	status, body, err := get(ctx, parsed.String(), u.APIKey)
	if err != nil {
		return nil, errors.New("请求失败")
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return nil, errors.New("上游不支持余额查询")
	}
	if status < 200 || status >= 300 {
		return nil, errors.New("上游返回 HTTP " + http.StatusText(status))
	}
	var r struct {
		Code *bool `json:"code"`
		Data *struct {
			TotalAvailable *float64 `json:"total_available"`
			Unlimited      bool     `json:"unlimited_quota"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &r) != nil || r.Data == nil {
		return nil, errors.New("响应格式无法识别")
	}
	if r.Code == nil || !*r.Code {
		return nil, errors.New("密钥无效")
	}
	if r.Data.Unlimited {
		return &Balance{Unlimited: true}, nil
	}
	if r.Data.TotalAvailable == nil {
		return nil, errors.New("响应格式无法识别")
	}
	per := u.QuotaPerUnit
	if per <= 0 {
		per = 500000
	}
	return &Balance{Remaining: *r.Data.TotalAvailable / per}, nil
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// FetchRates 读取上游声明的费率:sub2api 有专门的计费接口,new-api 从这把密钥的消费日志里读。
// 结果转换成时段列表。
func FetchRates(ctx context.Context, u *store.Upstream) ([]store.RateWindow, error) {
	switch u.Kind {
	case "sub2api":
		return fetchSub2APIRates(ctx, u)
	case "newapi":
		return fetchNewAPIRates(ctx, u)
	}
	return nil, errors.New("只有 sub2api 和 new-api 支持自动获取费率")
}

// ErrNoConsumeLog 表示 new-api 里这把密钥还没有消费记录,读不到倍率。
var ErrNoConsumeLog = errors.New("这把密钥还没有消费记录,发起一次请求后会自动获取")

// pingSettle 是发完请求后等消费记录落库的间隔,最多读 pingReads 次。
// 补发请求最多换 maxPingModels 个模型、总共不超过 pingBudget。
var (
	pingSettle = 700 * time.Millisecond
	pingReads  = 3
)

const (
	maxPingModels = 4
	pingBudget    = 60 * time.Second
)

// FetchRatesAuto 和 FetchRates 一样,但 new-api 上读不到任何消费记录时,
// 可以(mayPing)自己发一条输出上限 1 个 token 的请求制造一条记录,再读一次。
// pinged 表示是否真的发过请求,调用方据此限制发送频率。
func FetchRatesAuto(ctx context.Context, u *store.Upstream, mayPing bool) (rates []store.RateWindow, pinged bool, err error) {
	rates, err = FetchRates(ctx, u)
	if !errors.Is(err, ErrNoConsumeLog) || !mayPing {
		return rates, false, err
	}
	models := PingModels(u)
	if len(models) == 0 {
		return nil, false, errors.New("还没有消费记录,且没有可用的模型来发起一次请求")
	}
	// 站点上常常某个模型没有可用渠道、另一个却可以,所以失败后换下一个模型再试
	ctx, cancel := context.WithTimeout(ctx, pingBudget)
	defer cancel()
	var perr error
	tried := 0
	for _, model := range models {
		if tried == maxPingModels {
			break
		}
		tried++
		if perr = Ping(ctx, u, model); perr == nil {
			break
		}
		var pe *pingError
		if errors.As(perr, &pe) && pe.fatal() {
			break
		}
	}
	if perr != nil {
		msg := "还没有消费记录,发起请求失败:" + perr.Error()
		if tried > 1 {
			msg += fmt.Sprintf("(已试 %d 个模型)", tried)
		}
		return nil, true, errors.New(msg)
	}
	for i := 0; i < pingReads; i++ {
		select {
		case <-ctx.Done():
			return nil, true, ctx.Err()
		case <-time.After(pingSettle):
		}
		if rates, err = FetchRates(ctx, u); !errors.Is(err, ErrNoConsumeLog) {
			return rates, true, err
		}
	}
	return nil, true, err
}

// fetchNewAPIRates 读出这把密钥实际计费用的分组倍率。new-api 没有"按密钥查分组倍率"的接口,
// 但每条消费日志都记着当时的分组倍率(group_ratio)和该用户在这个分组的专属倍率(user_group_ratio,
// -1 表示没有),官方前端也按"专属优先"展示。所以取最近一条消费记录:真实请求和主动探测都会产生它。
// 倍率是那次请求时的值,站点调整后要等下一次请求才会更新。
func fetchNewAPIRates(ctx context.Context, u *store.Upstream) ([]store.RateWindow, error) {
	parsed, err := url.Parse(Root(u.BaseURL))
	if err != nil {
		return nil, errors.New("上游地址无效")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/api/log/token"
	status, body, err := get(ctx, parsed.String(), u.APIKey)
	if err != nil {
		return nil, errors.New("请求失败")
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return nil, errors.New("上游没有提供费率接口")
	}
	if status < 200 || status >= 300 {
		return nil, errors.New("上游返回 HTTP " + http.StatusText(status))
	}
	var r struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		Data    []struct {
			Type  int    `json:"type"`
			Other string `json:"other"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &r) != nil || r.Success == nil {
		return nil, errors.New("响应格式无法识别")
	}
	if !*r.Success {
		if r.Message != "" {
			return nil, errors.New(r.Message)
		}
		return nil, errors.New("密钥无效")
	}
	const consume = 2
	for _, l := range r.Data { // 最新的在前
		if l.Type != consume || l.Other == "" {
			continue
		}
		var other struct {
			GroupRatio     *float64 `json:"group_ratio"`
			UserGroupRatio *float64 `json:"user_group_ratio"`
		}
		if json.Unmarshal([]byte(l.Other), &other) != nil {
			continue
		}
		ratio := other.GroupRatio
		if other.UserGroupRatio != nil && *other.UserGroupRatio != -1 {
			ratio = other.UserGroupRatio
		}
		if ratio == nil || *ratio < 0 {
			continue
		}
		return []store.RateWindow{{Label: "全天", Start: "00:00", End: "00:00", Multiplier: *ratio}}, nil
	}
	return nil, ErrNoConsumeLog
}

// fetchSub2APIRates 读取 sub2api 上游声明的费率:分组倍率,以及可选的高峰时段倍率。
// 开启高峰时为"高峰"和"平时"两段,否则全天一段。
func fetchSub2APIRates(ctx context.Context, u *store.Upstream) ([]store.RateWindow, error) {
	status, body, err := get(ctx, Endpoint(u, "/v1/sub2api/billing"), u.APIKey)
	if err != nil {
		return nil, errors.New("请求失败")
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return nil, errors.New("上游没有提供费率接口")
	}
	if status < 200 || status >= 300 {
		return nil, errors.New("上游返回 HTTP " + http.StatusText(status))
	}
	var r struct {
		Resolved    *float64 `json:"resolved_rate_multiplier"`
		PeakEnabled *bool    `json:"peak_rate_enabled"`
		PeakStart   string   `json:"peak_start"`
		PeakEnd     string   `json:"peak_end"`
		PeakRate    *float64 `json:"peak_rate_multiplier"`
		Timezone    string   `json:"timezone"`
	}
	if json.Unmarshal(body, &r) != nil || r.Resolved == nil || r.PeakEnabled == nil || *r.Resolved < 0 {
		return nil, errors.New("响应格式无法识别")
	}
	base := *r.Resolved
	if !*r.PeakEnabled {
		return []store.RateWindow{{Label: "全天", Start: "00:00", End: "00:00", Multiplier: base}}, nil
	}
	if r.PeakRate == nil || r.PeakStart == "" || r.PeakEnd == "" || r.Timezone == "" {
		return nil, errors.New("高峰费率信息不完整")
	}
	if !timewin.Valid(r.PeakStart, r.PeakEnd) {
		return nil, errors.New("高峰时间格式无法识别")
	}
	return []store.RateWindow{
		{Label: "高峰", Start: r.PeakStart, End: r.PeakEnd, Multiplier: round6(base * *r.PeakRate), Timezone: r.Timezone},
		{Label: "平时", Start: r.PeakEnd, End: r.PeakStart, Multiplier: base, Timezone: r.Timezone},
	}, nil
}
