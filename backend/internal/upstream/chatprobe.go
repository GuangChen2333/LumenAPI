package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/usage"
)

// probePrompt 要尽量短:每次探测都是真实调用,按分钟计会累计。
const probePrompt = `Reply with only "ok".`

const probeTimeout = 40 * time.Second

// ChatResult 是一次真实对话探测的结果。
type ChatResult struct {
	OK        bool
	LatencyMS int
	TTFTMS    *int     // 首字时间
	TPS       *float64 // 生成速度;输出太短时为 nil
	Err       string
}

// ChatProbe 向上游发一条极短的流式对话请求,量出首字时间、总耗时和生成速度。
// claude 模型走 Anthropic Messages,其余走 Chat Completions。
func ChatProbe(ctx context.Context, u *store.Upstream, model string) ChatResult {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	claude := strings.HasPrefix(strings.ToLower(model), "claude")
	send := func(tokenField string) (*http.Response, time.Time, error) {
		path, payload := "/v1/chat/completions", map[string]any{
			"model": model, "stream": true, tokenField: 16,
			"stream_options": map[string]any{"include_usage": true},
			"messages":       []map[string]string{{"role": "user", "content": probePrompt}},
		}
		if claude {
			path, payload = "/v1/messages", map[string]any{
				"model": model, "stream": true, "max_tokens": 16,
				"messages": []map[string]string{{"role": "user", "content": probePrompt}},
			}
		}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint(u, path), bytes.NewReader(raw))
		if err != nil {
			return nil, time.Time{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+u.APIKey)
		req.Header.Set("x-api-key", u.APIKey)
		if claude {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		started := time.Now()
		resp, err := HTTPClientNoTimeout.Do(req)
		return resp, started, err
	}

	resp, started, err := send("max_tokens")
	if err == nil && !claude && resp.StatusCode == http.StatusBadRequest {
		// 推理类模型不接受 max_tokens,要改用 max_completion_tokens
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if bytes.Contains(body, []byte("max_completion_tokens")) {
			resp, started, err = send("max_completion_tokens")
		} else {
			return ChatResult{Err: fmt.Sprintf("HTTP 400:%s", snippet(body))}
		}
	}
	if err != nil {
		return ChatResult{Err: "无法连接:" + simplify(err).Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ChatResult{LatencyMS: int(time.Since(started).Milliseconds()), Err: fmt.Sprintf("HTTP %d:%s", resp.StatusCode, snippet(body))}
	}

	sniff := usage.NewSniffer(strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream"))
	_, copyErr := io.Copy(sniff, resp.Body)
	end := time.Now()
	tokens := sniff.Finish()
	res := ChatResult{LatencyMS: int(end.Sub(started).Milliseconds())}
	first, hasFirst := sniff.FirstTokenAt()
	if hasFirst {
		ttft := int(first.Sub(started).Milliseconds())
		res.TTFTMS = &ttft
		res.TPS = usage.TPS(tokens.Output, first, end)
	}
	switch {
	case copyErr != nil:
		res.Err = "响应中断:" + simplify(copyErr).Error()
	case !hasFirst && tokens.Output == 0:
		res.Err = "响应里没有生成内容"
	default:
		res.OK = true
	}
	return res
}

// pingError 是 Ping 失败的原因。Status 为 0 表示没有收到响应(连不上、超时)。
type pingError struct {
	Status int
	msg    string
}

func (e *pingError) Error() string { return e.msg }

// fatal 表示换一个模型也不会好:连不上,或者密钥本身无效。
func (e *pingError) fatal() bool { return e.Status == 0 || e.Status == http.StatusUnauthorized }

// Ping 发一条最小的非流式请求(输出上限 1 个 token),只为让站点产生一条消费记录。
// claude 模型走 Anthropic Messages,其余走 Chat Completions。
func Ping(ctx context.Context, u *store.Upstream, model string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	claude := strings.HasPrefix(strings.ToLower(model), "claude")
	send := func(tokenField string) (*http.Response, error) {
		path, payload := "/v1/chat/completions", map[string]any{
			"model": model, tokenField: 1, "messages": []map[string]string{{"role": "user", "content": "hi"}},
		}
		if claude {
			path, payload = "/v1/messages", map[string]any{
				"model": model, "max_tokens": 1, "messages": []map[string]string{{"role": "user", "content": "hi"}},
			}
		}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint(u, path), bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+u.APIKey)
		req.Header.Set("x-api-key", u.APIKey)
		if claude {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		return HTTPClientNoTimeout.Do(req)
	}

	resp, err := send("max_tokens")
	if err == nil && !claude && resp.StatusCode == http.StatusBadRequest {
		// 推理类模型不接受 max_tokens,要改用 max_completion_tokens
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if bytes.Contains(body, []byte("max_completion_tokens")) {
			resp, err = send("max_completion_tokens")
		} else {
			return &pingError{Status: http.StatusBadRequest, msg: "HTTP 400:" + snippet(body)}
		}
	}
	if err != nil {
		return &pingError{msg: "无法连接:" + simplify(err).Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &pingError{Status: resp.StatusCode, msg: fmt.Sprintf("HTTP %d:%s", resp.StatusCode, snippet(body))}
	}
	return nil
}

// 名字里带这些词的多半不是对话模型,发对话请求只会失败。
var nonChatHints = []string{"embed", "image", "dall-e", "tts", "whisper", "audio", "speech", "moderation", "rerank", "sora", "video"}

func looksLikeChat(model string) bool {
	m := strings.ToLower(model)
	for _, h := range nonChatHints {
		if strings.Contains(m, h) {
			return false
		}
	}
	return true
}

// PingModels 列出补发请求可以依次尝试的模型:管理员指定的探测模型,名字像小模型的,然后是其余的对话模型。
func PingModels(u *store.Upstream) []string {
	var out []string
	seen := map[string]bool{}
	add := func(m string) {
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	add(u.ProbeModel)
	models := u.ActiveModels()
	for _, hint := range cheapHints {
		for _, m := range models {
			if looksLikeChat(m) && strings.Contains(strings.ToLower(m), hint) {
				add(m)
			}
		}
	}
	for _, m := range models {
		if looksLikeChat(m) {
			add(m)
		}
	}
	return out
}

func snippet(b []byte) string {
	var p struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &p) == nil {
		if p.Error.Message != "" {
			msg = p.Error.Message
		} else if p.Message != "" {
			msg = p.Message
		}
	}
	if r := []rune(msg); len(r) > 120 {
		msg = string(r[:120]) + "…"
	}
	return msg
}

// 探测时优先选便宜、快的小模型:名字里带这些词的先用。
var cheapHints = []string{"haiku", "nano", "mini", "flash-lite", "flash", "lite", "small", "turbo"}

// PickProbeModel 选择探测用的模型:管理员指定的优先,否则在启用的模型里挑名字像小模型的,再不行取第一个。
func PickProbeModel(u *store.Upstream) string {
	if u.ProbeModel != "" {
		return u.ProbeModel
	}
	models := u.ActiveModels()
	for _, hint := range cheapHints {
		for _, m := range models {
			if strings.Contains(strings.ToLower(m), hint) && !strings.Contains(strings.ToLower(m), "embed") {
				return m
			}
		}
	}
	if len(models) > 0 {
		return models[0]
	}
	return ""
}
