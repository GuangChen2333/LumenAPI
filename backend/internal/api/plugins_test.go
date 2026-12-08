package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lumenapi/lumenapi/internal/store"
)

const modePlugin = `
export const meta = { config: {
  mode: { type: 'select', options: ['fast', 'safe'], default: 'fast' },
  limit: { type: 'number', min: 1 },
  name: { type: 'string', required: true },
} }
export default { completion() {} }`

func TestPluginInputGroupScopeRejectsPreRouteHooks(t *testing.T) {
	in := pluginInput{Name: "a", Source: `export default { request() {}, route() {}, completion() {} }`, Match: store.PluginMatch{Groups: []int64{1}}}
	msg := in.valid(nil)
	if !strings.Contains(msg, "request、route") || !strings.Contains(msg, "分组") {
		t.Errorf("应说明哪些钩子不能按分组限定: %q", msg)
	}
	ok := pluginInput{Name: "a", Source: `export default { prompt() {}, completion() {}, usage() {} }`, Match: store.PluginMatch{Groups: []int64{1}}}
	if msg := ok.valid(nil); msg != "" {
		t.Errorf("选出分组之后的钩子可以限定: %q", msg)
	}
	none := pluginInput{Name: "a", Source: `export default { request() {} }`}
	if msg := none.valid(nil); msg != "" {
		t.Errorf("没设分组范围时不受限: %q", msg)
	}
}

func TestPluginInputConfigHandling(t *testing.T) {
	// 带了 config:按声明校验类型,但不要求必填
	in := pluginInput{Name: "a", Source: modePlugin, Config: json.RawMessage(`{"mode":"safe","extra":1}`)}
	if msg := in.valid(nil); msg != "" {
		t.Fatalf("%q", msg)
	}
	if string(in.Config) != `{"mode":"safe"}` {
		t.Errorf("未声明的键应丢弃: %s", in.Config)
	}
	bad := pluginInput{Name: "a", Source: modePlugin, Config: json.RawMessage(`{"mode":"turbo"}`)}
	if msg := bad.valid(nil); !strings.Contains(msg, "不在选项里") {
		t.Errorf("%q", msg)
	}

	// 没带 config:沿用已保存的,新代码下已经不合法的项被丢掉,而不是让保存失败
	keep := json.RawMessage(`{"mode":"removed","limit":3,"name":"n"}`)
	re := pluginInput{Name: "a", Source: modePlugin}
	if msg := re.valid(keep); msg != "" {
		t.Fatalf("%q", msg)
	}
	if string(re.Config) != `{"limit":3,"name":"n"}` && string(re.Config) != `{"name":"n","limit":3}` {
		t.Errorf("%s", re.Config)
	}
}
