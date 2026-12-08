package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/lumenapi/lumenapi/internal/store"
)

// Meta 是插件用 export const meta 声明的信息。
type Meta struct {
	Name        string        `json:"name"`
	Permissions []string      `json:"permissions"`
	Tick        string        `json:"tick"`
	TickEvery   time.Duration `json:"-"`
	Config      Fields        `json:"config"`
	FailClosed  []string      `json:"failClosed"`
}

const minTick = time.Minute

// parseMeta 解析 meta 的 JSON。配置项的顺序就是 meta.config 里的书写顺序,所以要用 JSON 文本而不是导出的 map。
func parseMeta(raw []byte) (Meta, error) {
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("meta 格式不对:%v", err)
	}
	for _, p := range m.Permissions {
		if p != "kv" && p != "fetch" {
			return m, fmt.Errorf("meta.permissions 里没有 %q,可用:kv、fetch", p)
		}
	}
	for _, f := range m.FailClosed {
		if !Hook(f).valid() {
			return m, fmt.Errorf("meta.failClosed 里的 %q 不是钩子", f)
		}
	}
	if err := m.Config.check(false); err != nil {
		return m, err
	}
	if m.Tick != "" {
		d, err := time.ParseDuration(m.Tick)
		if err != nil || d < minTick {
			return m, fmt.Errorf("meta.tick 需要是不小于 %s 的时长,例如 \"5m\"", minTick)
		}
		m.TickEvery = d
	}
	return m, nil
}

// Allows 报告插件是否声明了某个权限。
func (m Meta) Allows(perm string) bool {
	for _, p := range m.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}

// Scope 描述一次请求,用来判断插件是否要处理它。空字段表示不适用,不参与判断。
type Scope struct {
	KeyID    int64
	KeyName  string
	Model    string
	Protocol string
	// GroupID 是这一次尝试用的上游分组,选出上游之前为 0
	GroupID int64
}

// Match 是插件的作用范围,空列表表示不限。
type Match struct {
	Keys      []int64
	Models    []string // 支持 * 与 ? 通配
	Protocols []string
	Groups    []int64
}

func matchFrom(m store.PluginMatch) Match {
	return Match{Keys: m.Keys, Models: m.Models, Protocols: m.Protocols, Groups: m.Groups}
}

// 在选出候选上游之前运行的钩子,这时还不知道请求会走哪个分组,不能按分组限定作用范围。
// models 只有密钥信息,同样不行;event 和 tick 不按范围过滤。prompt 在候选上游确定之后运行,可以。
var preRouteHooks = []Hook{HookAuth, HookRequest, HookRoute, HookModels}

// Allows 报告 scope 是否在范围内。
func (m Match) Allows(s Scope) bool {
	if len(m.Groups) > 0 {
		ok := false
		for _, g := range m.Groups {
			if g == s.GroupID {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if len(m.Keys) > 0 && s.KeyID != 0 {
		ok := false
		for _, k := range m.Keys {
			if k == s.KeyID {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if len(m.Protocols) > 0 && s.Protocol != "" {
		ok := false
		for _, p := range m.Protocols {
			if p == s.Protocol {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if len(m.Models) > 0 && s.Model != "" {
		ok := false
		for _, pat := range m.Models {
			if matched, _ := path.Match(pat, s.Model); matched {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// ---- 键值存储 ---------------------------------------------------------------

const (
	maxKVKeys  = 2000
	maxKVValue = 64 << 10
)

type kvEntry struct {
	val json.RawMessage
	exp time.Time // 零值表示不过期
}

// KV 是一个插件的键值存储。读写都在内存里,由 Manager 定期写回数据库。
type KV struct {
	st       *store.Store
	pluginID int64

	mu      sync.Mutex
	items   map[string]kvEntry
	dirty   map[string]bool
	deleted map[string]bool
}

func newKV(st *store.Store, pluginID int64, loaded map[string]store.KVItem) *KV {
	kv := &KV{st: st, pluginID: pluginID, items: map[string]kvEntry{}, dirty: map[string]bool{}, deleted: map[string]bool{}}
	for k, it := range loaded {
		e := kvEntry{val: it.Value}
		if it.ExpiresAt != nil {
			e.exp = *it.ExpiresAt
		}
		kv.items[k] = e
	}
	return kv
}

func (kv *KV) live(k string) (kvEntry, bool) {
	e, ok := kv.items[k]
	if !ok {
		return e, false
	}
	if !e.exp.IsZero() && time.Now().After(e.exp) {
		delete(kv.items, k)
		kv.deleted[k] = true
		delete(kv.dirty, k)
		return e, false
	}
	return e, true
}

// Get 返回键对应的值。
func (kv *KV) Get(k string) (any, bool) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	e, ok := kv.live(k)
	if !ok {
		return nil, false
	}
	var v any
	_ = json.Unmarshal(e.val, &v)
	return v, true
}

func (kv *KV) put(k string, raw json.RawMessage, ttl time.Duration) error {
	if len(raw) > maxKVValue {
		return fmt.Errorf("kv 的值不能超过 %d KB", maxKVValue>>10)
	}
	if _, exists := kv.items[k]; !exists && len(kv.items) >= maxKVKeys {
		return fmt.Errorf("kv 最多保存 %d 个键", maxKVKeys)
	}
	e := kvEntry{val: raw}
	if ttl > 0 {
		e.exp = time.Now().Add(ttl)
	}
	kv.items[k] = e
	kv.dirty[k] = true
	delete(kv.deleted, k)
	return nil
}

// Set 写入一个值,ttl 大于 0 时到期后自动消失。
func (kv *KV) Set(k string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("kv 的值无法序列化为 JSON")
	}
	kv.mu.Lock()
	defer kv.mu.Unlock()
	return kv.put(k, raw, ttl)
}

// Delete 删除一个键。
func (kv *KV) Delete(k string) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	if _, ok := kv.items[k]; ok {
		delete(kv.items, k)
		delete(kv.dirty, k)
		kv.deleted[k] = true
	}
}

// Incr 把数字加 by 并返回新值,键不存在时从 0 开始。保留原有的过期时间。
func (kv *KV) Incr(k string, by float64) (float64, error) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	cur := 0.0
	var exp time.Time
	if e, ok := kv.live(k); ok {
		if err := json.Unmarshal(e.val, &cur); err != nil {
			return 0, fmt.Errorf("kv 的键 %q 不是数字", k)
		}
		exp = e.exp
	}
	cur += by
	raw, _ := json.Marshal(cur)
	if err := kv.put(k, raw, 0); err != nil {
		return 0, err
	}
	e := kv.items[k]
	e.exp = exp
	kv.items[k] = e
	return cur, nil
}

// Snapshot 返回当前未过期的全部键值,用于后台查看。
func (kv *KV) Snapshot() map[string]any {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	out := map[string]any{}
	for k := range kv.items {
		if e, ok := kv.live(k); ok {
			var v any
			_ = json.Unmarshal(e.val, &v)
			out[k] = v
		}
	}
	return out
}

// Clear 清空内存里的全部键,下次 Flush 时一并从数据库删除。
func (kv *KV) Clear() {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	for k := range kv.items {
		kv.deleted[k] = true
	}
	kv.items = map[string]kvEntry{}
	kv.dirty = map[string]bool{}
}

// Flush 把变更写回数据库。
func (kv *KV) Flush(ctx context.Context) error {
	kv.mu.Lock()
	set := map[string]store.KVItem{}
	for k := range kv.dirty {
		e := kv.items[k]
		it := store.KVItem{Value: e.val}
		if !e.exp.IsZero() {
			t := e.exp
			it.ExpiresAt = &t
		}
		set[k] = it
	}
	var del []string
	for k := range kv.deleted {
		del = append(del, k)
	}
	kv.dirty, kv.deleted = map[string]bool{}, map[string]bool{}
	kv.mu.Unlock()
	if err := kv.st.SavePluginKV(ctx, kv.pluginID, set, del); err != nil {
		// 写失败时把变更放回去,下次再试
		kv.mu.Lock()
		for k := range set {
			if _, still := kv.items[k]; still {
				kv.dirty[k] = true
			}
		}
		for _, k := range del {
			kv.deleted[k] = true
		}
		kv.mu.Unlock()
		return err
	}
	return nil
}

// object 生成脚本里的 kv 全局对象:get、set、delete、incr。
func (kv *KV) object(vm *goja.Runtime) *goja.Object {
	o := vm.NewObject()
	_ = o.Set("get", func(call goja.FunctionCall) goja.Value {
		v, ok := kv.Get(call.Argument(0).String())
		if !ok {
			return goja.Undefined()
		}
		return vm.ToValue(v)
	})
	_ = o.Set("set", func(call goja.FunctionCall) goja.Value {
		var ttl time.Duration
		if a := call.Argument(2); !goja.IsUndefined(a) && !goja.IsNull(a) {
			ttl = time.Duration(a.ToFloat() * float64(time.Second))
		}
		if err := kv.Set(call.Argument(0).String(), call.Argument(1).Export(), ttl); err != nil {
			panic(vm.NewGoError(err))
		}
		return goja.Undefined()
	})
	_ = o.Set("delete", func(call goja.FunctionCall) goja.Value {
		kv.Delete(call.Argument(0).String())
		return goja.Undefined()
	})
	_ = o.Set("incr", func(call goja.FunctionCall) goja.Value {
		by := 1.0
		if a := call.Argument(1); !goja.IsUndefined(a) {
			by = a.ToFloat()
		}
		n, err := kv.Incr(call.Argument(0).String(), by)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(n)
	})
	return o
}
