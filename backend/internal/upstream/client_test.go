package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

func serve(t *testing.T, routes map[string]string) *store.Upstream {
	t.Helper()
	mux := http.NewServeMux()
	for path, body := range routes {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer k" {
				http.Error(w, "no", 401)
				return
			}
			_, _ = w.Write([]byte(body))
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &store.Upstream{BaseURL: srv.URL + "/v1/", APIPrefix: "/v1", APIKey: "k", Kind: "sub2api", QuotaPerUnit: 500000}
}

func TestRoot(t *testing.T) {
	for in, want := range map[string]string{"https://a.com/": "https://a.com", "https://a.com/v1": "https://a.com", "https://a.com/v1/": "https://a.com", " https://a.com/x ": "https://a.com/x"} {
		if got := Root(in); got != want {
			t.Errorf("%q → %q want %q", in, got, want)
		}
	}
}

func TestFetchBalanceSub2API(t *testing.T) {
	u := serve(t, map[string]string{"/v1/usage": `{"isValid":true,"remaining":12.5}`})
	b, err := FetchBalance(context.Background(), u)
	if err != nil || b.Remaining != 12.5 || b.Unlimited {
		t.Fatalf("%+v %v", b, err)
	}
	u = serve(t, map[string]string{"/v1/usage": `{"isValid":true}`})
	if b, err := FetchBalance(context.Background(), u); err != nil || !b.Unlimited {
		t.Fatalf("unlimited: %+v %v", b, err)
	}
	u = serve(t, map[string]string{"/v1/usage": `{"isValid":false}`})
	if _, err := FetchBalance(context.Background(), u); err == nil {
		t.Fatal("invalid key must error")
	}
}

func TestFetchBalanceNewAPI(t *testing.T) {
	u := serve(t, map[string]string{"/api/usage/token": `{"code":true,"data":{"total_available":250000,"unlimited_quota":false}}`})
	u.Kind = "newapi"
	b, err := FetchBalance(context.Background(), u)
	if err != nil || b.Remaining != 0.5 {
		t.Fatalf("%+v %v", b, err)
	}
	u.QuotaPerUnit = 100000
	if b, _ := FetchBalance(context.Background(), u); b.Remaining != 2.5 {
		t.Fatalf("custom quota: %+v", b)
	}
}

func TestFetchRates(t *testing.T) {
	u := serve(t, map[string]string{"/v1/sub2api/billing": `{"resolved_rate_multiplier":0.8,"peak_rate_enabled":true,"peak_start":"10:00","peak_end":"18:00","peak_rate_multiplier":1.5,"timezone":"Asia/Shanghai"}`})
	rates, err := FetchRates(context.Background(), u)
	if err != nil || len(rates) != 2 || rates[0].Multiplier != 1.2 || rates[1].Multiplier != 0.8 || rates[0].Timezone != "Asia/Shanghai" {
		t.Fatalf("%+v %v", rates, err)
	}
	// 时区生效:UTC 03:00 是上海 11:00,处于高峰
	up := &store.Upstream{RateMode: "auto", Rates: rates}
	if m := Multiplier(up, time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)); m != 1.2 {
		t.Fatalf("peak got %v", m)
	}
	if m := Multiplier(up, time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)); m != 0.8 { // 上海 20:00
		t.Fatalf("off-peak got %v", m)
	}

	u = serve(t, map[string]string{"/v1/sub2api/billing": `{"resolved_rate_multiplier":1,"peak_rate_enabled":false}`})
	rates, err = FetchRates(context.Background(), u)
	if err != nil || len(rates) != 1 || rates[0].Start != rates[0].End || rates[0].Multiplier != 1 {
		t.Fatalf("no-peak: %+v %v", rates, err)
	}

	u.Kind = "custom"
	if _, err := FetchRates(context.Background(), u); err == nil {
		t.Fatal("custom upstreams have no rate source")
	}
	u = serve(t, map[string]string{})
	if _, err := FetchRates(context.Background(), u); err == nil {
		t.Fatal("missing endpoint must error")
	}
}

// 每条日志的 other 是一个 JSON 字符串;最新的在前。
func newAPILogs(logs ...string) string {
	return `{"success":true,"data":[` + strings.Join(logs, ",") + `]}`
}

func TestFetchNewAPIRates(t *testing.T) {
	fetch := func(body string) ([]store.RateWindow, error) {
		u := serve(t, map[string]string{"/api/log/token": body})
		u.Kind = "newapi"
		return FetchRates(context.Background(), u)
	}

	// 取最近一条消费记录的分组倍率;更早的记录、非消费类型的记录都不看
	rates, err := fetch(newAPILogs(
		`{"type":5,"other":"{\"group_ratio\":9}"}`,
		`{"type":2,"other":"{\"group_ratio\":1.5,\"user_group_ratio\":-1}"}`,
		`{"type":2,"other":"{\"group_ratio\":1}"}`,
	))
	if err != nil || len(rates) != 1 || rates[0].Multiplier != 1.5 || rates[0].Start != rates[0].End {
		t.Fatalf("latest consume log wins: %+v %v", rates, err)
	}

	// 专属倍率优先于分组倍率
	rates, err = fetch(newAPILogs(`{"type":2,"other":"{\"group_ratio\":2,\"user_group_ratio\":0.6}"}`))
	if err != nil || rates[0].Multiplier != 0.6 {
		t.Fatalf("user ratio wins: %+v %v", rates, err)
	}

	// 解析不了的记录跳过,继续往旧的找
	rates, err = fetch(newAPILogs(`{"type":2,"other":""}`, `{"type":2,"other":"not json"}`, `{"type":2,"other":"{\"model_ratio\":1}"}`, `{"type":2,"other":"{\"group_ratio\":0.8}"}`))
	if err != nil || rates[0].Multiplier != 0.8 {
		t.Fatalf("skip unusable logs: %+v %v", rates, err)
	}

	// 倍率为 0(免费分组)是有效值
	if rates, err = fetch(newAPILogs(`{"type":2,"other":"{\"group_ratio\":0}"}`)); err != nil || rates[0].Multiplier != 0 {
		t.Fatalf("zero ratio: %+v %v", rates, err)
	}

	for name, body := range map[string]string{
		"no logs yet":    newAPILogs(),
		"only errors":    newAPILogs(`{"type":5,"other":"{\"group_ratio\":3}"}`),
		"api failure":    `{"success":false,"message":"无效的令牌"}`,
		"not a new-api":  `{"isValid":true}`,
		"negative ratio": newAPILogs(`{"type":2,"other":"{\"group_ratio\":-3}"}`),
	} {
		if _, err := fetch(body); err == nil {
			t.Errorf("%s must be an error", name)
		}
	}
	if _, err := fetch(`{"success":false,"message":"无效的令牌"}`); err == nil || err.Error() != "无效的令牌" {
		t.Errorf("the site's own message is surfaced: %v", err)
	}

	u := serve(t, map[string]string{})
	u.Kind = "newapi"
	if _, err := FetchRates(context.Background(), u); err == nil {
		t.Fatal("missing endpoint must error")
	}
}

// newAPISite 是一个模拟的 new-api:chat 请求之后(logAfterChat)才会在日志里出现一条消费记录。
type newAPISite struct {
	chats        []string       // 收到的 chat 请求体
	models       []string       // 收到的 chat 请求用的模型,按顺序
	rejectMax    bool           // 模拟推理模型:不接受 max_tokens
	logAfterChat bool           // 有一次成功的 chat 之后才出现消费记录
	failModels   map[string]int // 这些模型一律返回这个状态码(例如 503:没有可用渠道)
	succeeded    int
}

func (n *newAPISite) upstream(t *testing.T) *store.Upstream {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/log/token", func(w http.ResponseWriter, r *http.Request) {
		if n.succeeded > 0 && n.logAfterChat {
			_, _ = w.Write([]byte(newAPILogs(`{"type":2,"other":"{\"group_ratio\":1.5}"}`)))
			return
		}
		_, _ = w.Write([]byte(newAPILogs()))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n.chats = append(n.chats, string(body))
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		n.models = append(n.models, req.Model)
		if status := n.failModels[req.Model]; status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"当前分组下模型 ` + req.Model + ` 无可用渠道"}}`))
			return
		}
		if n.rejectMax && strings.Contains(string(body), `"max_tokens"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: max_tokens. Use max_completion_tokens instead."}}`))
			return
		}
		n.succeeded++
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"h"}}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &store.Upstream{BaseURL: srv.URL, APIPrefix: "/v1", APIKey: "k", Kind: "newapi", Models: []string{"gpt-5-mini"}}
}

func fastPing(t *testing.T) {
	t.Helper()
	old := pingSettle
	pingSettle = time.Millisecond
	t.Cleanup(func() { pingSettle = old })
}

func TestFetchRatesAutoPingsWhenThereIsNoConsumeLog(t *testing.T) {
	fastPing(t)
	site := &newAPISite{logAfterChat: true}
	u := site.upstream(t)

	rates, pinged, err := FetchRatesAuto(context.Background(), u, true)
	if err != nil || !pinged || len(rates) != 1 || rates[0].Multiplier != 1.5 {
		t.Fatalf("%+v pinged=%v %v", rates, pinged, err)
	}
	if len(site.chats) != 1 || !strings.Contains(site.chats[0], `"max_tokens":1`) || !strings.Contains(site.chats[0], `"gpt-5-mini"`) || strings.Contains(site.chats[0], `"stream"`) {
		t.Fatalf("one tiny non-streaming request expected: %v", site.chats)
	}

	// 已经有记录时不再发请求
	if _, pinged, err = FetchRatesAuto(context.Background(), u, true); err != nil || pinged || len(site.chats) != 1 {
		t.Fatalf("no second ping: pinged=%v %v chats=%d", pinged, err, len(site.chats))
	}
}

func TestFetchRatesAutoDoesNotPingWhenNotAllowed(t *testing.T) {
	site := &newAPISite{logAfterChat: true}
	_, pinged, err := FetchRatesAuto(context.Background(), site.upstream(t), false)
	if !errors.Is(err, ErrNoConsumeLog) || pinged || len(site.chats) != 0 {
		t.Fatalf("pinged=%v %v chats=%d", pinged, err, len(site.chats))
	}
}

func TestFetchRatesAutoRetriesWithMaxCompletionTokens(t *testing.T) {
	fastPing(t)
	site := &newAPISite{logAfterChat: true, rejectMax: true}
	rates, _, err := FetchRatesAuto(context.Background(), site.upstream(t), true)
	if err != nil || len(rates) != 1 {
		t.Fatalf("%+v %v", rates, err)
	}
	if len(site.chats) != 2 || !strings.Contains(site.chats[1], `"max_completion_tokens":1`) {
		t.Fatalf("second request must use max_completion_tokens: %v", site.chats)
	}
}

func TestFetchRatesAutoGivesUpWhenSiteKeepsNoLogs(t *testing.T) {
	fastPing(t)
	site := &newAPISite{logAfterChat: false} // 站点关了消费日志
	_, pinged, err := FetchRatesAuto(context.Background(), site.upstream(t), true)
	if !errors.Is(err, ErrNoConsumeLog) || !pinged || len(site.chats) != 1 {
		t.Fatalf("pinged=%v %v chats=%d", pinged, err, len(site.chats))
	}
}

func TestFetchRatesAutoReportsWhyItCouldNotPing(t *testing.T) {
	fastPing(t)
	site := &newAPISite{}
	noModels := site.upstream(t)
	noModels.Models = nil
	if _, pinged, err := FetchRatesAuto(context.Background(), noModels, true); err == nil || pinged || !strings.Contains(err.Error(), "没有可用的模型") {
		t.Fatalf("pinged=%v %v", pinged, err)
	}
	broken := site.upstream(t)
	broken.BaseURL = "http://127.0.0.1:1"
	if _, _, err := FetchRatesAuto(context.Background(), broken, true); err == nil {
		t.Fatal("unreachable site must be an error")
	}
}

// 站点上常常某个模型没有可用渠道、另一个却可以:失败后要自动换下一个模型。
func TestFetchRatesAutoSwitchesModelWhenOneFails(t *testing.T) {
	fastPing(t)
	site := &newAPISite{logAfterChat: true, failModels: map[string]int{"gpt-5-mini": 503, "gpt-5-nano": 403}}
	u := site.upstream(t)
	u.Models = []string{"gpt-5", "gpt-5-mini", "text-embedding-3-small", "gpt-5-nano", "claude-sonnet"}

	rates, pinged, err := FetchRatesAuto(context.Background(), u, true)
	if err != nil || !pinged || len(rates) != 1 || rates[0].Multiplier != 1.5 {
		t.Fatalf("%+v pinged=%v %v", rates, pinged, err)
	}
	// 小模型排前面(nano、mini 都失败),然后是其余对话模型;嵌入模型不会被拿来发对话请求
	if got := strings.Join(site.models, ","); got != "gpt-5-nano,gpt-5-mini,gpt-5" {
		t.Fatalf("tried models: %s", got)
	}
}

func TestFetchRatesAutoStopsAfterFewModels(t *testing.T) {
	fastPing(t)
	site := &newAPISite{logAfterChat: true, failModels: map[string]int{}}
	u := site.upstream(t)
	u.Models = []string{"a", "b", "c", "d", "e", "f"}
	for _, m := range u.Models {
		site.failModels[m] = 502
	}
	_, pinged, err := FetchRatesAuto(context.Background(), u, true)
	if err == nil || !pinged || len(site.models) != maxPingModels || !strings.Contains(err.Error(), "已试 4 个模型") {
		t.Fatalf("pinged=%v %v tried=%v", pinged, err, site.models)
	}
}

func TestFetchRatesAutoDoesNotSwitchWhenTheKeyIsInvalid(t *testing.T) {
	fastPing(t)
	site := &newAPISite{logAfterChat: true, failModels: map[string]int{"gpt-5-mini": 401}}
	u := site.upstream(t)
	u.Models = []string{"gpt-5-mini", "gpt-5"}
	_, _, err := FetchRatesAuto(context.Background(), u, true)
	if err == nil || len(site.models) != 1 || !strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), "已试") {
		t.Fatalf("an invalid key fails the same way for every model: %v tried=%v", err, site.models)
	}
}

func TestPingModelsOrderAndFilter(t *testing.T) {
	u := &store.Upstream{
		ProbeModel:     "my-probe",
		Models:         []string{"gpt-5", "dall-e-3", "gpt-5-mini", "whisper-1", "claude-haiku", "bge-rerank", "my-probe", "gemini-flash"},
		DisabledModels: []string{"gemini-flash"},
	}
	got := strings.Join(PingModels(u), ",")
	if got != "my-probe,claude-haiku,gpt-5-mini,gpt-5" {
		t.Fatalf("got %s", got)
	}
	if len(PingModels(&store.Upstream{Models: []string{"text-embedding-3-small", "whisper-1"}})) != 0 {
		t.Fatal("no chat model means nothing to try")
	}
}

// newAPIAccountSite 模拟 new-api 的两个余额接口:密钥自己的额度(令牌设为无限额度)和账号余额。
func newAPIAccountSite(t *testing.T, accountBody string, accountStatus int) (*store.Upstream, *http.Header) {
	t.Helper()
	var seen http.Header
	mux := http.NewServeMux()
	mux.HandleFunc("/api/usage/token", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":true,"data":{"unlimited_quota":true,"total_available":-127}}`))
	})
	mux.HandleFunc("/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.WriteHeader(accountStatus)
		_, _ = w.Write([]byte(accountBody))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	u := &store.Upstream{BaseURL: srv.URL + "/v1/", APIPrefix: "/v1", APIKey: "group-key", Kind: "newapi", QuotaPerUnit: 500000}
	return u, &seen
}

func TestFetchBalanceNewAPIUsesAccountTokenWhenSet(t *testing.T) {
	u, seen := newAPIAccountSite(t, `{"success":true,"message":"","data":{"quota":1270573,"used_quota":14702605}}`, 200)
	u.AccountToken, u.AccountUserID = " acct-token ", "42"

	b, err := FetchBalance(context.Background(), u)
	if err != nil || b.Unlimited || math.Abs(b.Remaining-2.541146) > 1e-6 {
		t.Fatalf("account balance in dollars: %+v %v", b, err)
	}
	if (*seen).Get("Authorization") != "Bearer acct-token" || (*seen).Get("New-Api-User") != "42" {
		t.Fatalf("the account token (not the group key) and user id must be sent: %v", *seen)
	}
}

func TestFetchBalanceNewAPIWithoutUserIDOmitsHeader(t *testing.T) {
	u, seen := newAPIAccountSite(t, `{"success":true,"data":{"quota":500000}}`, 200)
	u.AccountToken = "acct-token"
	if b, err := FetchBalance(context.Background(), u); err != nil || b.Remaining != 1 {
		t.Fatalf("%+v %v", b, err)
	}
	if _, has := (*seen)["New-Api-User"]; has {
		t.Fatal("no user id configured, no header")
	}
}

func TestFetchBalanceNewAPIFallsBackToTheKeyQuotaWithoutAccountToken(t *testing.T) {
	u, _ := newAPIAccountSite(t, `{"success":true,"data":{"quota":1}}`, 200)
	b, err := FetchBalance(context.Background(), u)
	if err != nil || !b.Unlimited {
		t.Fatalf("without an account token the key's own quota is used: %+v %v", b, err)
	}
}

func TestFetchNewAPIAccountErrors(t *testing.T) {
	for name, c := range map[string]struct {
		body    string
		status  int
		contain string
	}{
		"invalid token, site message": {`{"success":false,"message":"无权进行此操作,access token 无效"}`, 401, "access token 无效"},
		"forbidden":                   {`{"success":false,"message":"scope missing"}`, 403, "HTTP 403):scope missing"},
		"success false":               {`{"success":false,"message":"用户已被封禁"}`, 200, "用户已被封禁"},
		"no data":                     {`{"success":true}`, 200, "无法识别"},
		"no quota":                    {`{"success":true,"data":{"username":"x"}}`, 200, "无法识别"},
		"not json":                    {`<html>login</html>`, 200, "无法识别"},
		"missing endpoint":            {`nope`, 404, "不支持账号余额查询"},
		"server error":                {`{"message":"boom"}`, 500, "HTTP 500:boom"},
	} {
		u, _ := newAPIAccountSite(t, c.body, c.status)
		u.AccountToken = "t"
		if _, err := FetchBalance(context.Background(), u); err == nil || !strings.Contains(err.Error(), c.contain) {
			t.Errorf("%s: want error containing %q, got %v", name, c.contain, err)
		}
	}
}
