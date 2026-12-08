package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
)

// 配置表单:插件在 meta.config 里声明字段,后台用统一的组件渲染成配置页,保存时按声明校验。
// 插件只描述要什么,不写任何界面代码。

// 字段类型。值类型有值,布局类型(section、notice)只用来排版,不产生配置值。
const (
	FieldString      = "string"
	FieldNumber      = "number"
	FieldBoolean     = "boolean"
	FieldSelect      = "select"
	FieldMultiselect = "multiselect"
	FieldKeys        = "keys"   // API 密钥,多选,值是密钥 ID 数组
	FieldGroups      = "groups" // 渠道分组,多选,值是分组 ID 数组
	FieldList        = "list"   // 可增删的行,每行由子字段组成
	FieldMap         = "map"    // 键值表
	FieldSection     = "section"
	FieldNotice      = "notice"
)

var (
	scalarFields = map[string]bool{FieldString: true, FieldNumber: true, FieldBoolean: true, FieldSelect: true, FieldMultiselect: true, FieldKeys: true, FieldGroups: true}
	layoutFields = map[string]bool{FieldSection: true, FieldNotice: true}
)

const fieldTypeList = "string、number、boolean、select、multiselect、keys、groups、list、map、section、notice"

const (
	maxFieldText  = 20000
	maxListRows   = 200
	maxMapEntries = 200
	maxMapKey     = 200
	maxIDs        = 500
)

// ConfigField 描述一个配置项,后台据此生成表单。
type ConfigField struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Multiline   bool     `json:"multiline"`
	Required    bool     `json:"required"`
	Default     any      `json:"default"`
	Min         *float64 `json:"min"`
	Max         *float64 `json:"max"`
	// Options 是 select 与 multiselect 的选项
	Options []ConfigOption `json:"options"`
	// Fields 是 list 每一行的子字段
	Fields Fields `json:"fields"`
	// ValueType 是 map 的值类型:string(默认)、number、boolean
	ValueType  string  `json:"valueType"`
	KeyLabel   string  `json:"keyLabel"`
	ValueLabel string  `json:"valueLabel"`
	AddLabel   string  `json:"addLabel"`
	ShowIf     *ShowIf `json:"showIf"`
}

// ShowIf 让字段只在另一个同级字段满足条件时显示。equals 和 in 都没写时,表示那个字段"有值"(非空、非 0、非 false)。
type ShowIf struct {
	Field  string `json:"field"`
	Equals any    `json:"equals"`
	In     []any  `json:"in"`
	Not    bool   `json:"not"`
}

// ConfigOption 是选项。meta 里可以写成字符串、数字,或 { value, label }。
type ConfigOption struct {
	Value any    `json:"value"`
	Label string `json:"label"`
}

func (o *ConfigOption) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch t := v.(type) {
	case string, float64:
		o.Value, o.Label = t, fmt.Sprint(t)
	case map[string]any:
		o.Value, _ = t["value"]
		o.Label, _ = t["label"].(string)
		switch o.Value.(type) {
		case string, float64:
		default:
			return errors.New("选项的 value 需要是文本或数字")
		}
		if o.Label == "" {
			o.Label = fmt.Sprint(o.Value)
		}
	default:
		return errors.New("选项需要是文本、数字或 { value, label }")
	}
	return nil
}

// Fields 是按声明顺序排列的配置项。meta.config 写成对象,键是配置项的名字,顺序就是表单里的顺序。
type Fields []ConfigField

func (fs *Fields) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*fs = nil
		return nil
	}
	if len(b) > 0 && b[0] == '[' {
		var list []ConfigField
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		*fs = list
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("config 需要是对象")
	}
	var out []ConfigField
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		var f ConfigField
		if err := dec.Decode(&f); err != nil {
			return fmt.Errorf("配置项 %v 的格式不对:%v", key, err)
		}
		f.Name = key.(string)
		out = append(out, f)
	}
	*fs = out
	return nil
}

func (fs Fields) find(name string) *ConfigField {
	for i := range fs {
		if fs[i].Name == name {
			return &fs[i]
		}
	}
	return nil
}

func (f ConfigField) title() string {
	if f.Label != "" {
		return f.Label
	}
	return f.Name
}

// check 校验声明本身:类型、选项、子字段、条件引用、默认值。inList 为 true 时是 list 的子字段,只允许值类型里的简单字段。
func (fs Fields) check(inList bool) error {
	for _, f := range fs {
		if f.Name == "" {
			return errors.New("配置项的名字不能为空")
		}
		if !scalarFields[f.Type] && !layoutFields[f.Type] && f.Type != FieldList && f.Type != FieldMap {
			return fmt.Errorf("配置项 %s 的 type 必须是 %s", f.Name, fieldTypeList)
		}
		if inList && !scalarFields[f.Type] {
			return fmt.Errorf("list 的子字段 %s 不能是 %s,可用:string、number、boolean、select、multiselect、keys、groups", f.Name, f.Type)
		}
		switch f.Type {
		case FieldSelect, FieldMultiselect:
			if len(f.Options) == 0 {
				return fmt.Errorf("配置项 %s 需要 options", f.Name)
			}
			seen := map[any]bool{}
			for _, o := range f.Options {
				if seen[o.Value] {
					return fmt.Errorf("配置项 %s 的选项 %v 重复", f.Name, o.Value)
				}
				seen[o.Value] = true
			}
		case FieldNumber:
			if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
				return fmt.Errorf("配置项 %s 的 min 大于 max", f.Name)
			}
		case FieldList:
			if len(f.Fields) == 0 {
				return fmt.Errorf("配置项 %s 需要 fields", f.Name)
			}
			if err := f.Fields.check(true); err != nil {
				return fmt.Errorf("配置项 %s:%w", f.Name, err)
			}
		case FieldMap:
			switch f.ValueType {
			case "", FieldString, FieldNumber, FieldBoolean:
			default:
				return fmt.Errorf("配置项 %s 的 valueType 必须是 string、number 或 boolean", f.Name)
			}
		case FieldNotice:
			if f.Label == "" && f.Description == "" {
				return fmt.Errorf("配置项 %s 是 notice,需要 label 或 description", f.Name)
			}
		}
		if f.ShowIf != nil {
			ref := fs.find(f.ShowIf.Field)
			if ref == nil || ref.Name == f.Name || layoutFields[ref.Type] {
				return fmt.Errorf("配置项 %s 的 showIf.field 要指向同级的另一个值类型字段", f.Name)
			}
		}
		if f.Default != nil {
			if layoutFields[f.Type] {
				return fmt.Errorf("配置项 %s 是布局类型,不能有 default", f.Name)
			}
			if _, err := f.clean(f.Default, false); err != nil {
				return fmt.Errorf("配置项 %s 的默认值不合法:%v", f.Name, err)
			}
		}
	}
	return nil
}

// visible 按 showIf 判断字段在当前取值下是否显示。引用的字段没填时按它的默认值算。
func (fs Fields) visible(f ConfigField, values map[string]any) bool {
	if f.ShowIf == nil {
		return true
	}
	ref := fs.find(f.ShowIf.Field)
	if ref == nil {
		return true
	}
	v, ok := values[ref.Name]
	if !ok {
		v = ref.Default
	}
	var hit bool
	switch {
	case f.ShowIf.Equals != nil:
		hit = reflect.DeepEqual(v, f.ShowIf.Equals)
	case len(f.ShowIf.In) > 0:
		for _, x := range f.ShowIf.In {
			if reflect.DeepEqual(v, x) {
				hit = true
			}
		}
	default:
		hit = !emptyValue(v) && v != false && v != float64(0)
	}
	return hit != f.ShowIf.Not
}

func emptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

// clean 校验并整理一个值。返回的值只含合法内容。
func (f ConfigField) clean(v any, strict bool) (any, error) {
	switch f.Type {
	case FieldString:
		s, ok := v.(string)
		if !ok {
			return nil, errors.New("需要是文本")
		}
		if len(s) > maxFieldText {
			return nil, fmt.Errorf("不能超过 %d 个字节", maxFieldText)
		}
		return s, nil
	case FieldNumber:
		n, ok := v.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errors.New("需要是数字")
		}
		if f.Min != nil && n < *f.Min {
			return nil, fmt.Errorf("不能小于 %v", *f.Min)
		}
		if f.Max != nil && n > *f.Max {
			return nil, fmt.Errorf("不能大于 %v", *f.Max)
		}
		return n, nil
	case FieldBoolean:
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("需要是开关")
		}
		return b, nil
	case FieldSelect:
		if !f.hasOption(v) {
			return nil, errors.New("不在选项里")
		}
		return v, nil
	case FieldMultiselect:
		list, ok := v.([]any)
		if !ok {
			return nil, errors.New("需要是数组")
		}
		out := make([]any, 0, len(list))
		seen := map[any]bool{}
		for _, x := range list {
			if !f.hasOption(x) {
				return nil, fmt.Errorf("%v 不在选项里", x)
			}
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
		return out, nil
	case FieldKeys, FieldGroups:
		list, ok := v.([]any)
		if !ok {
			return nil, errors.New("需要是 ID 数组")
		}
		if len(list) > maxIDs {
			return nil, fmt.Errorf("最多 %d 个", maxIDs)
		}
		out := make([]any, 0, len(list))
		seen := map[float64]bool{}
		for _, x := range list {
			n, ok := x.(float64)
			if !ok || n < 1 || n != math.Trunc(n) {
				return nil, errors.New("ID 需要是正整数")
			}
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
		return out, nil
	case FieldList:
		rows, ok := v.([]any)
		if !ok {
			return nil, errors.New("需要是数组")
		}
		if len(rows) > maxListRows {
			return nil, fmt.Errorf("最多 %d 行", maxListRows)
		}
		out := make([]any, 0, len(rows))
		for i, r := range rows {
			m, ok := r.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("第 %d 行需要是对象", i+1)
			}
			row, err := f.Fields.cleanValues(m, strict)
			if err != nil {
				return nil, fmt.Errorf("第 %d 行的%w", i+1, err)
			}
			out = append(out, row)
		}
		return out, nil
	case FieldMap:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("需要是对象")
		}
		if len(m) > maxMapEntries {
			return nil, fmt.Errorf("最多 %d 项", maxMapEntries)
		}
		elem := ConfigField{Type: FieldString}
		if f.ValueType != "" {
			elem.Type = f.ValueType
		}
		out := make(map[string]any, len(m))
		for k, x := range m {
			if k == "" || len(k) > maxMapKey {
				return nil, fmt.Errorf("键需要是 1 到 %d 个字节的文本", maxMapKey)
			}
			c, err := elem.clean(x, strict)
			if err != nil {
				return nil, fmt.Errorf("%q 的值%v", k, err)
			}
			out[k] = c
		}
		return out, nil
	}
	return nil, errors.New("这个类型没有值")
}

func (f ConfigField) hasOption(v any) bool {
	for _, o := range f.Options {
		if o.Value == v {
			return true
		}
	}
	return false
}

// cleanValues 按声明校验一组配置值(顶层或 list 的一行)。声明里没有的键丢弃;
// 因 showIf 隐藏的字段保留已有的值,但不要求必填。
func (fs Fields) cleanValues(in map[string]any, strict bool) (map[string]any, error) {
	out := map[string]any{}
	for _, f := range fs {
		if layoutFields[f.Type] {
			continue
		}
		v, present := in[f.Name]
		if !present || v == nil {
			if strict && f.Required && fs.visible(f, in) && emptyValue(f.Default) {
				return nil, fmt.Errorf("配置项「%s」不能为空", f.title())
			}
			continue
		}
		c, err := f.clean(v, strict)
		if err != nil {
			return nil, fmt.Errorf("配置项「%s」%v", f.title(), err)
		}
		if strict && f.Required && fs.visible(f, in) && emptyValue(c) {
			return nil, fmt.Errorf("配置项「%s」不能为空", f.title())
		}
		out[f.Name] = c
	}
	return out, nil
}

// ValidateConfig 按 meta.config 的声明校验管理员提交的配置,返回整理后的 JSON。
// strict 为 true 时还要求必填项已填(配置页保存时);保存插件代码时不要求,因为配置可能还没填。
func ValidateConfig(schema Fields, raw json.RawMessage, strict bool) (json.RawMessage, error) {
	in := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil || in == nil {
			return nil, errors.New("配置必须是 JSON 对象")
		}
	}
	out, err := schema.cleanValues(in, strict)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	return b, err
}

// SanitizeConfig 丢掉不符合声明的配置项,返回剩下的。插件代码改了之后,旧配置里可能有已经不合法的值
// (比如被删掉的选项),保存代码时不应该因此失败,这些项回到默认值即可。
func SanitizeConfig(schema Fields, raw json.RawMessage) json.RawMessage {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil {
		return json.RawMessage(`{}`)
	}
	out := map[string]any{}
	for _, f := range schema {
		v, ok := in[f.Name]
		if !ok || layoutFields[f.Type] {
			continue
		}
		if c, err := f.clean(v, false); err == nil {
			out[f.Name] = c
		}
	}
	b, _ := json.Marshal(out)
	return b
}

// mergeConfig 用 meta 里的默认值补全管理员填写的配置,list 的每一行也补全子字段的默认值。
func mergeConfig(schema Fields, saved json.RawMessage) map[string]any {
	var in map[string]any
	_ = json.Unmarshal(saved, &in)
	return schema.fillDefaults(in)
}

// blank 是没有默认值时字段的空值。集合、文本和开关都有空值,插件读 ctx.config 时不用先判断 undefined;
// number 和 select 没有合理的空值,没填就是 undefined。
func (f ConfigField) blank() (any, bool) {
	switch f.Type {
	case FieldString:
		return "", true
	case FieldBoolean:
		return false, true
	case FieldMultiselect, FieldKeys, FieldGroups, FieldList:
		return []any{}, true
	case FieldMap:
		return map[string]any{}, true
	}
	return nil, false
}

func (fs Fields) fillDefaults(in map[string]any) map[string]any {
	out := map[string]any{}
	for _, f := range fs {
		if layoutFields[f.Type] {
			continue
		}
		if f.Default != nil {
			out[f.Name] = f.Default
		} else if v, ok := f.blank(); ok {
			out[f.Name] = v
		}
	}
	for k, v := range in {
		out[k] = v
	}
	for _, f := range fs {
		if f.Type != FieldList {
			continue
		}
		rows, _ := out[f.Name].([]any)
		filled := make([]any, len(rows))
		for i, r := range rows {
			if m, ok := r.(map[string]any); ok {
				filled[i] = f.Fields.fillDefaults(m)
			} else {
				filled[i] = r
			}
		}
		if rows != nil {
			out[f.Name] = filled
		}
	}
	return out
}

// CheckGroupScope 报告插件定义的钩子能不能按分组限定作用范围。
// 分组在调度之后才确定,在这之前运行的钩子不知道请求会走哪个分组。
func CheckGroupScope(declared []Hook) error {
	var bad []string
	for _, h := range declared {
		for _, p := range preRouteHooks {
			if h == p {
				bad = append(bad, string(h))
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("插件定义了 %s 钩子,它们在选出分组之前运行,不能按分组限定作用范围。请取消所选的分组,或者去掉这些钩子", strings.Join(bad, "、"))
	}
	return nil
}
