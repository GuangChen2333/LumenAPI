package plugin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// formPlugin 用到了每一种字段。键故意不按字母序,用来确认表单顺序就是书写顺序。
const formPlugin = `
export const meta = {
  config: {
    zeta: { type: 'section', label: '基础' },
    mode: { type: 'select', label: '模式', options: ['fast', { value: 'safe', label: '安全' }], default: 'fast' },
    limit: { type: 'number', label: '上限', min: 1, max: 100, default: 10, showIf: { field: 'mode', equals: 'fast' } },
    tags: { type: 'multiselect', label: '标签', options: ['a', 'b', 'c'] },
    note: { type: 'notice', description: '只是说明' },
    name: { type: 'string', label: '名称', required: true, showIf: { field: 'mode', in: ['safe'] } },
    keys: { type: 'keys', label: '密钥' },
    groups: { type: 'groups', label: '分组' },
    on: { type: 'boolean', label: '启用', default: true },
    rules: {
      type: 'list', label: '规则', addLabel: '添加规则',
      fields: {
        model: { type: 'string', label: '模型', required: true },
        cap: { type: 'number', label: '上限', default: 5 },
        strict: { type: 'boolean', label: '严格', showIf: { field: 'model' } },
      },
    },
    headers: { type: 'map', label: '请求头', valueType: 'string', keyLabel: '名称', valueLabel: '值' },
    weights: { type: 'map', label: '权重', valueType: 'number' },
    alpha: { type: 'string', label: '末项', multiline: true },
  },
}
export default { completion() {} }
`

func formSchema(t *testing.T) Fields {
	t.Helper()
	prog, err := Compile(formPlugin)
	if err != nil {
		t.Fatal(err)
	}
	return prog.Meta().Config
}

func TestConfigFormKeepsDeclarationOrder(t *testing.T) {
	var got []string
	for _, f := range formSchema(t) {
		got = append(got, f.Name)
	}
	want := "zeta mode limit tags note name keys groups on rules headers weights alpha"
	if strings.Join(got, " ") != want {
		t.Errorf("顺序不对:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	rules := formSchema(t).find("rules")
	if len(rules.Fields) != 3 || rules.Fields[0].Name != "model" || rules.Fields[2].Name != "strict" {
		t.Errorf("list 的子字段也要保持顺序: %+v", rules.Fields)
	}
	if mode := formSchema(t).find("mode"); len(mode.Options) != 2 || mode.Options[0].Label != "fast" || mode.Options[1].Label != "安全" {
		t.Errorf("选项可以写成字符串或 { value, label }: %+v", mode.Options)
	}
}

func TestValidateConfig(t *testing.T) {
	s := formSchema(t)
	ok := func(name, in string) map[string]any {
		t.Helper()
		out, err := ValidateConfig(s, json.RawMessage(in), true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var m map[string]any
		_ = json.Unmarshal(out, &m)
		return m
	}
	bad := func(name, in, want string, strict bool) {
		t.Helper()
		_, err := ValidateConfig(s, json.RawMessage(in), strict)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: 应该报错含 %q,实际 %v", name, want, err)
		}
	}

	m := ok("全部合法", `{"mode":"fast","limit":20,"tags":["a","b","a"],"keys":[1,2],"groups":[3],"on":false,
		"rules":[{"model":"gpt-*","cap":3},{"model":"x"}],"headers":{"X-A":"1"},"weights":{"g1":0.5},"alpha":"z","unknown":1}`)
	if _, has := m["unknown"]; has {
		t.Error("声明里没有的键应丢弃")
	}
	if tags := m["tags"].([]any); len(tags) != 2 {
		t.Errorf("多选去重: %v", tags)
	}
	if len(m["rules"].([]any)) != 2 {
		t.Errorf("%v", m["rules"])
	}

	bad("类型不对", `{"limit":"x"}`, "需要是数字", false)
	bad("低于下限", `{"limit":0}`, "不能小于 1", false)
	bad("高于上限", `{"limit":101}`, "不能大于 100", false)
	bad("选项外的值", `{"mode":"other"}`, "不在选项里", false)
	bad("多选里有选项外的值", `{"tags":["z"]}`, "z 不在选项里", false)
	bad("密钥 ID 不是整数", `{"keys":[1.5]}`, "正整数", false)
	bad("list 行缺必填", `{"rules":[{"cap":1}]}`, "第 1 行", true)
	bad("list 行类型不对", `{"rules":[{"model":"a","cap":"x"}]}`, "第 1 行", false)
	bad("map 值类型", `{"weights":{"a":"x"}}`, "\"a\" 的值", false)
	bad("map 空键", `{"headers":{"":"x"}}`, "键需要是", false)

	// 必填项只在配置页保存(strict)时检查;被 showIf 隐藏的必填项不检查
	if _, err := ValidateConfig(s, json.RawMessage(`{"mode":"safe"}`), false); err != nil {
		t.Errorf("保存代码时不要求必填: %v", err)
	}
	bad("可见的必填项没填", `{"mode":"safe"}`, "名称", true)
	ok("隐藏的必填项不检查", `{"mode":"fast"}`)
	ok("必填项填了", `{"mode":"safe","name":"n"}`)
	bad("必填项是空白", `{"mode":"safe","name":"  "}`, "不能为空", true)
}

func TestShowIfSemantics(t *testing.T) {
	s := formSchema(t)
	limit, name := *s.find("limit"), *s.find("name")
	if !s.visible(limit, map[string]any{}) {
		t.Error("引用的字段没填时按默认值算:mode 默认 fast")
	}
	if s.visible(limit, map[string]any{"mode": "safe"}) {
		t.Error("equals 不满足应隐藏")
	}
	if !s.visible(name, map[string]any{"mode": "safe"}) || s.visible(name, map[string]any{"mode": "fast"}) {
		t.Error("in 判断不对")
	}
	rules := s.find("rules")
	strict := *rules.Fields.find("strict")
	if rules.Fields.visible(strict, map[string]any{"model": ""}) || !rules.Fields.visible(strict, map[string]any{"model": "x"}) {
		t.Error("没写 equals / in 时表示有值")
	}
	not := ConfigField{Name: "n", ShowIf: &ShowIf{Field: "mode", Equals: "fast", Not: true}}
	if s.visible(not, map[string]any{"mode": "fast"}) || !s.visible(not, map[string]any{"mode": "safe"}) {
		t.Error("not 取反")
	}
}

func TestMetaConfigSchemaErrors(t *testing.T) {
	cases := map[string]string{
		"未知类型":          `{ a: { type: 'color' } }`,
		"select 没选项":    `{ a: { type: 'select' } }`,
		"选项重复":          `{ a: { type: 'select', options: ['x', 'x'] } }`,
		"min 大于 max":    `{ a: { type: 'number', min: 5, max: 1 } }`,
		"list 没子字段":     `{ a: { type: 'list' } }`,
		"list 嵌套 list":  `{ a: { type: 'list', fields: { b: { type: 'list', fields: { c: { type: 'string' } } } } } }`,
		"list 里放布局":     `{ a: { type: 'list', fields: { b: { type: 'section' } } } }`,
		"map 值类型不对":     `{ a: { type: 'map', valueType: 'list' } }`,
		"notice 没内容":    `{ a: { type: 'notice' } }`,
		"showIf 指向不存在":  `{ a: { type: 'string', showIf: { field: 'nope' } } }`,
		"showIf 指向自己":   `{ a: { type: 'string', showIf: { field: 'a' } } }`,
		"showIf 指向布局":   `{ s: { type: 'section', label: 'x' }, a: { type: 'string', showIf: { field: 's' } } }`,
		"默认值类型不对":       `{ a: { type: 'number', default: 'x' } }`,
		"默认值不在选项里":      `{ a: { type: 'select', options: ['x'], default: 'y' } }`,
		"布局类型有 default": `{ a: { type: 'section', default: 1 } }`,
	}
	for name, cfg := range cases {
		src := "export const meta = { config: " + cfg + " }\nexport default { completion() {} }"
		if _, err := Compile(src); err == nil {
			t.Errorf("%s 应该报错", name)
		}
	}
}

func TestMergeConfigFillsDefaultsIncludingListRows(t *testing.T) {
	s := formSchema(t)
	got := mergeConfig(s, json.RawMessage(`{"rules":[{"model":"a"},{"model":"b","cap":1}],"limit":7}`))
	if got["mode"] != "fast" || got["on"] != true || got["limit"] != float64(7) {
		t.Errorf("顶层默认值与已保存的值: %v", got)
	}
	rows := got["rules"].([]any)
	if rows[0].(map[string]any)["cap"] != float64(5) || rows[1].(map[string]any)["cap"] != float64(1) {
		t.Errorf("list 每一行补全子字段默认值,已有的值不动: %v", rows)
	}
	if _, has := got["note"]; has {
		t.Error("布局类型不产生值")
	}

	// 没填也没默认值的字段,集合、文本、开关有空值,插件读取时不用判断 undefined
	empty := mergeConfig(s, nil)
	if tags, ok := empty["tags"].([]any); !ok || len(tags) != 0 {
		t.Errorf("multiselect 的空值是 []: %v", empty["tags"])
	}
	if h, ok := empty["headers"].(map[string]any); !ok || len(h) != 0 {
		t.Errorf("map 的空值是 {}: %v", empty["headers"])
	}
	if empty["alpha"] != "" || empty["keys"] == nil || empty["rules"] == nil {
		t.Errorf("%v", empty)
	}
	if _, has := empty["name"]; !has || empty["name"] != "" {
		t.Errorf("string 的空值是空串: %v", empty["name"])
	}
}

func TestSanitizeConfigDropsInvalidEntries(t *testing.T) {
	s := formSchema(t)
	out := SanitizeConfig(s, json.RawMessage(`{"mode":"removed-option","limit":50,"tags":["a"],"rules":[{"cap":"x"}],"unknown":1}`))
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	if _, has := m["mode"]; has {
		t.Errorf("已经不在选项里的值应丢弃,回到默认值: %v", m)
	}
	if _, has := m["rules"]; has {
		t.Errorf("不合法的 list 整项丢弃: %v", m)
	}
	if m["limit"] != float64(50) || len(m["tags"].([]any)) != 1 {
		t.Errorf("合法的保留: %v", m)
	}
}

func TestMatchByGroup(t *testing.T) {
	m := Match{Groups: []int64{3, 5}}
	if !m.Allows(Scope{GroupID: 5}) || m.Allows(Scope{GroupID: 4}) {
		t.Error("按分组过滤")
	}
	if m.Allows(Scope{}) {
		t.Error("还没选出分组时不匹配(这类钩子在保存时就被拒绝)")
	}
	if !(Match{}).Allows(Scope{}) {
		t.Error("没设分组范围时不限")
	}
}

func TestGroupScopedPluginOnlyRunsForItsGroups(t *testing.T) {
	m := newTestManager(t, testPlugin{
		name: "g", match: Match{Groups: []int64{3}},
		src: `export default { completion() { return { text: 'x' } } }`,
	})
	in := CompletionInput{Scope: scope(), Completion: Completion{Text: "a"}, Rewritable: true}
	in.Scope.GroupID = 3
	if out := m.Completion(context.Background(), in); out.Text == nil {
		t.Error("匹配的分组应运行")
	}
	in.Scope.GroupID = 4
	if out := m.Completion(context.Background(), in); out.Text != nil {
		t.Error("别的分组不应运行")
	}
}

func TestCheckGroupScope(t *testing.T) {
	if err := CheckGroupScope([]Hook{HookUpstreamRequest, HookCompletion, HookPrefix, HookFinish, HookEvent, HookTick}); err != nil {
		t.Errorf("选出分组之后的钩子可以按分组限定: %v", err)
	}
	err := CheckGroupScope([]Hook{HookRequest, HookCompletion, HookAuth})
	if err == nil || !strings.Contains(err.Error(), "request、auth") {
		t.Errorf("选分组之前的钩子应报错并列出名字: %v", err)
	}
	if err := CheckGroupScope([]Hook{HookPrompt}); err != nil {
		t.Errorf("prompt 在候选上游确定之后运行,可以按分组限定: %v", err)
	}
	for _, h := range []Hook{HookAuth, HookRequest, HookRoute, HookModels} {
		if CheckGroupScope([]Hook{h}) == nil {
			t.Errorf("%s 在选分组之前运行", h)
		}
	}
}
