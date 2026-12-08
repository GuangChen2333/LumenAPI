// Package usage 从上游响应里提取 token 用量和首字时间,支持各家协议的流式与非流式响应。
package usage

import (
	"bytes"
	"encoding/json"
	"regexp"
	"time"
)

// Tokens 是一次请求的 token 用量。Input 不含缓存命中和写入的部分,三者分别计价。
type Tokens struct {
	Input, Output, CacheRead, CacheWrite int64
}

// Sniffer 一边接收响应字节,一边从中提取用量。
// 流式响应按 SSE 行解析并记录首字出现的时刻,非流式响应整体缓存后解析。
type Sniffer struct {
	stream  bool
	pending []byte
	body    []byte
	usage   Tokens
	first   time.Time
	id      string
}

// responseID 匹配响应里第一个 "id":"...",取它作为这次响应的标识(Responses 的 resp_…、视频任务的 video_… 等)。
var responseID = regexp.MustCompile(`"(?:id|request_id)"\s*:\s*"([^"\s]{3,200})"`)

// ID 返回响应里出现的第一个对象 ID,没有时为空。非流式响应要在 Finish 之后调用。
func (s *Sniffer) ID() string { return s.id }

const maxBody = 8 << 20

func NewSniffer(stream bool) *Sniffer { return &Sniffer{stream: stream} }

func (s *Sniffer) Write(p []byte) (int, error) {
	if !s.stream {
		if len(s.body) < maxBody {
			s.body = append(s.body, p...)
		}
		return len(p), nil
	}
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			break
		}
		s.line(s.pending[:i])
		s.pending = s.pending[i+1:]
	}
	return len(p), nil
}

// 各协议里"带有实际文本的增量"的共同特征:content / text / delta / thinking 等字段的值非空。
var tokenDelta = regexp.MustCompile(`"(?:content|text|delta|thinking|reasoning_content|reasoning|partial_json)":"[^"]`)

func (s *Sniffer) line(l []byte) {
	l = bytes.TrimSpace(l)
	if !bytes.HasPrefix(l, []byte("data:")) {
		return
	}
	l = bytes.TrimSpace(l[5:])
	if len(l) == 0 || l[0] != '{' {
		return
	}
	if s.id == "" {
		if m := responseID.FindSubmatch(l); m != nil {
			s.id = string(m[1])
		}
	}
	if s.first.IsZero() && tokenDelta.Match(l) {
		s.first = time.Now()
	}
	if bytes.Contains(l, []byte("sage")) { // usage / usageMetadata
		s.absorb(l)
	}
}

// Finish 在响应结束后调用,返回累计的用量。
func (s *Sniffer) Finish() Tokens {
	if s.stream {
		if len(s.pending) > 0 {
			s.line(s.pending)
		}
	} else if len(s.body) > 0 {
		head := s.body[:min(len(s.body), 4096)]
		if m := responseID.FindSubmatch(head); m != nil {
			s.id = string(m[1])
		}
		s.absorb(s.body)
	}
	return s.usage
}

// FirstTokenAt 返回第一个文本增量出现的时刻;非流式响应或没有文本时返回 false。
func (s *Sniffer) FirstTokenAt() (time.Time, bool) { return s.first, !s.first.IsZero() }

func (s *Sniffer) absorb(raw []byte) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return
	}
	s.walk(v)
}

// walk 找出所有 usage / usageMetadata 对象,各字段取最大值(流式用量是累计值)。
func (s *Sniffer) walk(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if k == "usage" || k == "usageMetadata" {
				if m, ok := child.(map[string]any); ok {
					s.read(m)
				}
			}
			s.walk(child)
		}
	case []any:
		for _, child := range t {
			s.walk(child)
		}
	}
}

// read 统一各协议的口径:
//   - Anthropic:input_tokens 不含缓存,缓存读写是单独字段;
//   - OpenAI Chat / Responses、Gemini:输入总数包含缓存命中,需要减掉。
func (s *Sniffer) read(m map[string]any) {
	var u Tokens
	if _, ok := m["cache_read_input_tokens"]; ok || m["cache_creation_input_tokens"] != nil {
		u.Input = num(m["input_tokens"])
		u.CacheRead = num(m["cache_read_input_tokens"])
		u.CacheWrite = num(m["cache_creation_input_tokens"])
		u.Output = num(m["output_tokens"])
	} else {
		total := max(num(m["prompt_tokens"]), num(m["input_tokens"]), num(m["promptTokenCount"]))
		cached := max(nested(m, "prompt_tokens_details", "cached_tokens"), nested(m, "input_tokens_details", "cached_tokens"), num(m["cachedContentTokenCount"]))
		cached = min(cached, total)
		u.Input = total - cached
		u.CacheRead = cached
		u.Output = max(num(m["completion_tokens"]), num(m["output_tokens"]), num(m["candidatesTokenCount"]))
	}
	s.usage.Input = max(s.usage.Input, u.Input)
	s.usage.Output = max(s.usage.Output, u.Output)
	s.usage.CacheRead = max(s.usage.CacheRead, u.CacheRead)
	s.usage.CacheWrite = max(s.usage.CacheWrite, u.CacheWrite)
}

func nested(m map[string]any, outer, inner string) int64 {
	if o, ok := m[outer].(map[string]any); ok {
		return num(o[inner])
	}
	return 0
}

func num(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

// minTPSTokens 低于这个输出量时不计算 TPS:token 太少,时间间隔里的噪声远大于生成速度。
const minTPSTokens = 8

// TPS 计算生成速度(token/秒):首字之后产生的 token 数除以首字到结束的时间。
// 不是流式、输出太短或时间过短时返回 nil。
func TPS(output int64, first, end time.Time) *float64 {
	if first.IsZero() || output < minTPSTokens {
		return nil
	}
	secs := end.Sub(first).Seconds()
	if secs < 0.05 {
		return nil
	}
	v := float64(output-1) / secs // 第一个 token 在首字时刻已出现
	return &v
}
