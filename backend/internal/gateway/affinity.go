package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	affinityTTL = 30 * time.Minute
	affinityMax = 20000
)

// affinity 记住"某个会话或某个对象上次由哪个上游处理"。
//   - 会话:同一段对话的请求优先回到同一个上游,提示词缓存才能命中;
//   - 对象:Responses 的 resp_… 和视频任务这类对象只存在于创建它的上游,后续读取、续接要回到那里。
//
// 只保存在内存里,重启后失效;失效只是退回到按优先级重新挑选。
type affinity struct {
	mu sync.Mutex
	m  map[string]affinityEntry
}

type affinityEntry struct {
	upstream int64
	expires  time.Time
}

func newAffinity() *affinity { return &affinity{m: map[string]affinityEntry{}} }

func (a *affinity) Get(key string) (int64, bool) {
	if key == "" {
		return 0, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.m[key]
	if !ok || time.Now().After(e.expires) {
		delete(a.m, key)
		return 0, false
	}
	return e.upstream, true
}

func (a *affinity) Put(key string, upstream int64) {
	if key == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if len(a.m) >= affinityMax {
		for k, e := range a.m {
			if now.After(e.expires) {
				delete(a.m, k)
			}
		}
		for k := range a.m { // 仍然超限时随意丢掉一批,宁可退回重新挑选也不无限增长
			if len(a.m) < affinityMax*9/10 {
				break
			}
			delete(a.m, k)
		}
	}
	a.m[key] = affinityEntry{upstream: upstream, expires: now.Add(affinityTTL)}
}

// sessionHeaders 是各家客户端用来标识会话的请求头,值相同就视为同一段对话。
var sessionHeaders = []string{"X-Session-Id", "Session_id", "Session-Id", "X-Claude-Code-Session-Id"}

// affinityKeys 返回这次请求用来查找粘性上游的键,按可信程度从高到低:
// 续接的 Responses 对象、客户端声明的会话、对话开头内容的指纹。
func affinityKeys(protocol string, keyID int64, model string, h http.Header, body []byte) (object, session string) {
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(body, &doc)
	if raw, ok := doc["previous_response_id"]; ok {
		var id string
		if json.Unmarshal(raw, &id) == nil && id != "" {
			object = "id:" + id
		}
	}
	prefix := strconv.FormatInt(keyID, 10) + "|" + model + "|"
	for _, name := range sessionHeaders {
		if v := strings.TrimSpace(h.Get(name)); v != "" {
			return object, "s:" + hashKey(prefix+"h|"+v)
		}
	}
	if text := conversationHead(protocol, doc); text != "" {
		return object, "s:" + hashKey(prefix+text)
	}
	return object, ""
}

func hashKey(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:12])
}

// conversationHead 取出对话开头不会变的部分:系统提示加第一条用户消息。
// 同一段对话每轮请求都带着它们,所以它能代表这段对话。取不到时返回空,表示不做粘性。
func conversationHead(protocol string, doc map[string]json.RawMessage) string {
	var parts []string
	add := func(raw json.RawMessage) {
		if len(raw) > 0 {
			parts = append(parts, textOf(raw))
		}
	}
	switch protocol {
	case protoAnthropic:
		add(doc["system"])
		var msgs []json.RawMessage
		if json.Unmarshal(doc["messages"], &msgs) == nil && len(msgs) > 0 {
			add(msgs[0])
		}
	case protoResponses:
		add(doc["instructions"])
		var items []json.RawMessage
		if json.Unmarshal(doc["input"], &items) == nil && len(items) > 0 {
			add(items[0])
		} else {
			add(doc["input"])
		}
	case protoChat:
		var msgs []json.RawMessage
		if json.Unmarshal(doc["messages"], &msgs) != nil {
			return ""
		}
		sawUser := false
		for _, m := range msgs {
			var head struct {
				Role string `json:"role"`
			}
			_ = json.Unmarshal(m, &head)
			if head.Role == "system" || head.Role == "developer" {
				add(m)
			} else if !sawUser {
				add(m)
				sawUser = true
			}
			if sawUser {
				break
			}
		}
	case protoGemini:
		add(doc["systemInstruction"])
		var contents []json.RawMessage
		if json.Unmarshal(doc["contents"], &contents) == nil && len(contents) > 0 {
			add(contents[0])
		}
	}
	return strings.Join(parts, "\x00")
}

// textOf 把一段 JSON 里所有字符串拼起来,只用于生成指纹,不关心结构。
func textOf(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			b.WriteString(t)
			b.WriteByte(0)
		case []any:
			for _, c := range t {
				walk(c)
			}
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(t[k])
			}
		}
	}
	walk(v)
	return b.String()
}
