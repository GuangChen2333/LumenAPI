package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// maxInjected 是一次请求里所有注入文本的总长上限。
const maxInjected = 64 << 10

// Msg 是对话里的一条消息(只含文本)。
type Msg struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// View 是 prompt 钩子看到的只读视图,与协议无关。
type View struct {
	System   string         `json:"system"`
	Messages []Msg          `json:"messages"`
	Tools    []string       `json:"tools"`
	Params   map[string]any `json:"params"`
}

// Ops 是 prompt 钩子返回的声明式操作。应用顺序:redact → system → messages → params → tools。
type Ops struct {
	System   *SystemOp    `json:"system"`
	Messages *MessagesOp  `json:"messages"`
	Redact   []RedactRule `json:"redact"`
	Params   *ParamsOp    `json:"params"`
	Tools    *ToolsOp     `json:"tools"`
}

type SystemOp struct {
	Prepend string  `json:"prepend"`
	Append  string  `json:"append"`
	Replace *string `json:"replace"`
}

type MessagesOp struct {
	Prepend        []Msg `json:"prepend"`
	Append         []Msg `json:"append"`
	BeforeLastUser []Msg `json:"beforeLastUser"`
	LastUser       *struct {
		Prefix string `json:"prefix"`
		Suffix string `json:"suffix"`
	} `json:"lastUser"`
}

type RedactRule struct {
	Pattern string `json:"pattern"`
	Flags   string `json:"flags"`
	Replace string `json:"replace"`
}

type ParamsOp struct {
	Set    map[string]any `json:"set"`
	Delete []string       `json:"delete"`
}

// ToolDef 是插件注入的工具定义。
type ToolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type ToolsOp struct {
	Add    []ToolDef `json:"add"`
	Remove []string  `json:"remove"`
}

// protectedParams 是 params.set / delete 不允许碰的顶层字段。
var protectedParams = map[string]bool{
	"model": true, "messages": true, "input": true, "contents": true, "system": true, "instructions": true,
	"systemInstruction": true, "system_instruction": true, "tools": true, "stream": true,
}

// ReadView 把请求体整理成与协议无关的只读视图。
func ReadView(protocol string, body []byte) (View, error) {
	doc, err := decodeObject(body)
	if err != nil {
		return View{}, err
	}
	v := View{Messages: []Msg{}, Tools: toolNames(protocol, doc), Params: map[string]any{}}
	switch protocol {
	case ProtoChat:
		var sys []string
		for _, x := range asList(doc["messages"]) {
			m := asMap(x)
			if isSystemRole(str(m["role"])) {
				sys = append(sys, textOf(m["content"]))
			} else if t := textOf(m["content"]); t != "" {
				v.Messages = append(v.Messages, Msg{Role: str(m["role"]), Text: t})
			}
		}
		v.System = strings.Join(sys, "\n\n")
	case ProtoResponses:
		sys := []string{str(doc["instructions"])}
		items := doc["input"]
		if s, ok := items.(string); ok {
			v.Messages = append(v.Messages, Msg{Role: "user", Text: s})
		}
		for _, x := range asList(items) {
			m := asMap(x)
			switch role := str(m["role"]); {
			case isSystemRole(role):
				sys = append(sys, textOf(m["content"]))
			case role != "":
				if t := textOf(m["content"]); t != "" {
					v.Messages = append(v.Messages, Msg{Role: role, Text: t})
				}
			case m["type"] == "function_call_output":
				v.Messages = append(v.Messages, Msg{Role: "tool", Text: textOf(m["output"])})
			}
		}
		v.System = strings.TrimSpace(strings.Join(sys, "\n\n"))
	case ProtoAnthropic:
		v.System = textOf(doc["system"])
		for _, x := range asList(doc["messages"]) {
			m := asMap(x)
			role := str(m["role"])
			t := textOf(m["content"])
			if t == "" {
				continue
			}
			if role == "user" && !hasTextPart(m["content"]) {
				role = "tool"
			}
			v.Messages = append(v.Messages, Msg{Role: role, Text: t})
		}
	case ProtoGemini:
		v.System = textOf(asMap(firstOf(doc, "systemInstruction", "system_instruction"))["parts"])
		for _, x := range asList(doc["contents"]) {
			m := asMap(x)
			role := str(m["role"])
			if role == "model" {
				role = "assistant"
			} else if role == "" {
				role = "user"
			}
			if t := textOf(m["parts"]); t != "" {
				v.Messages = append(v.Messages, Msg{Role: role, Text: t})
			}
		}
	default:
		return View{}, fmt.Errorf("不支持的协议 %q", protocol)
	}
	if protocol == ProtoGemini {
		for k, val := range asMap(doc["generationConfig"]) {
			v.Params[k] = val
		}
	} else {
		for k, val := range doc {
			if !protectedParams[k] && k != "metadata" {
				v.Params[k] = val
			}
		}
	}
	return v, nil
}

func firstOf(doc map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := doc[k]; ok {
			return v
		}
	}
	return nil
}

func isSystemRole(r string) bool { return r == "system" || r == "developer" }

func hasTextPart(content any) bool {
	if _, ok := content.(string); ok {
		return true
	}
	for _, x := range asList(content) {
		if p := asMap(x); p != nil && isTextPart(p) {
			return true
		}
	}
	return false
}

// ApplyOps 把声明式操作落到请求体上,保持其余字段不变。
func ApplyOps(protocol string, body []byte, ops Ops) ([]byte, error) {
	doc, err := decodeObject(body)
	if err != nil {
		return nil, err
	}
	if n := injectedSize(ops); n > maxInjected {
		return nil, fmt.Errorf("注入文本共 %d 字节,超过 %d KB 上限", n, maxInjected>>10)
	}
	if len(ops.Redact) > 0 {
		if err := redact(protocol, doc, ops.Redact); err != nil {
			return nil, err
		}
	}
	if ops.System != nil {
		applySystem(protocol, doc, *ops.System)
	}
	if ops.Messages != nil {
		applyMessages(protocol, doc, *ops.Messages)
	}
	if ops.Params != nil {
		applyParams(protocol, doc, *ops.Params)
	}
	if ops.Tools != nil {
		applyTools(protocol, doc, *ops.Tools)
	}
	return encodeJSON(doc)
}

func injectedSize(o Ops) int {
	n := 0
	if o.System != nil {
		n += len(o.System.Prepend) + len(o.System.Append)
		if o.System.Replace != nil {
			n += len(*o.System.Replace)
		}
	}
	if o.Messages != nil {
		for _, l := range [][]Msg{o.Messages.Prepend, o.Messages.Append, o.Messages.BeforeLastUser} {
			for _, m := range l {
				n += len(m.Text)
			}
		}
		if lu := o.Messages.LastUser; lu != nil {
			n += len(lu.Prefix) + len(lu.Suffix)
		}
	}
	return n
}

// ---- 系统提示 ---------------------------------------------------------------

func applySystem(protocol string, doc map[string]any, op SystemOp) {
	switch protocol {
	case ProtoChat:
		msgs := asList(doc["messages"])
		if op.Replace != nil {
			kept := make([]any, 0, len(msgs)+1)
			if *op.Replace != "" {
				kept = append(kept, map[string]any{"role": "system", "content": *op.Replace})
			}
			for _, x := range msgs {
				if !isSystemRole(str(asMap(x)["role"])) {
					kept = append(kept, x)
				}
			}
			msgs = kept
		}
		if op.Prepend != "" {
			if i := firstIndex(msgs, func(m map[string]any) bool { return isSystemRole(str(m["role"])) }); i >= 0 {
				m := asMap(msgs[i])
				m["content"] = addPrefix(protocol, "system", m["content"], op.Prepend)
			} else {
				msgs = insertAt(msgs, 0, map[string]any{"role": "system", "content": op.Prepend})
			}
		}
		if op.Append != "" {
			if i := lastIndex(msgs, func(m map[string]any) bool { return isSystemRole(str(m["role"])) }); i >= 0 {
				m := asMap(msgs[i])
				m["content"] = addSuffix(protocol, "system", m["content"], op.Append)
			} else {
				msgs = insertAt(msgs, 0, map[string]any{"role": "system", "content": op.Append})
			}
		}
		doc["messages"] = msgs
	case ProtoResponses:
		cur := str(doc["instructions"])
		if op.Replace != nil {
			cur = *op.Replace
		}
		cur = joinText(joinText(op.Prepend, cur), op.Append)
		if cur != "" {
			doc["instructions"] = cur
		} else if op.Replace != nil {
			delete(doc, "instructions")
		}
	case ProtoAnthropic:
		cur := doc["system"]
		if op.Replace != nil {
			cur = *op.Replace
			if *op.Replace == "" {
				cur = nil
			}
		}
		if op.Prepend != "" {
			cur = addPrefix(protocol, "system", cur, op.Prepend)
		}
		if op.Append != "" {
			cur = addSuffix(protocol, "system", cur, op.Append)
		}
		if cur == nil {
			delete(doc, "system")
		} else {
			doc["system"] = cur
		}
	case ProtoGemini:
		key := "systemInstruction"
		if _, ok := doc["system_instruction"]; ok {
			key = "system_instruction"
		}
		si := asMap(doc[key])
		if si == nil {
			si = map[string]any{}
		}
		parts := asList(si["parts"])
		if op.Replace != nil {
			parts = nil
			if *op.Replace != "" {
				parts = []any{map[string]any{"text": *op.Replace}}
			}
		}
		if op.Prepend != "" {
			parts = insertAt(parts, 0, map[string]any{"text": op.Prepend})
		}
		if op.Append != "" {
			parts = append(parts, map[string]any{"text": op.Append})
		}
		if len(parts) == 0 {
			delete(doc, key)
		} else {
			si["parts"] = parts
			doc[key] = si
		}
	}
}

// ---- 消息 -------------------------------------------------------------------

// messageKey 返回消息数组所在的顶层字段。
func messageKey(protocol string) string {
	switch protocol {
	case ProtoGemini:
		return "contents"
	case ProtoResponses:
		return "input"
	}
	return "messages"
}

func contentKey(protocol string) string {
	if protocol == ProtoGemini {
		return "parts"
	}
	return "content"
}

func normRole(protocol, role string) string {
	if protocol == ProtoGemini {
		if role == "model" {
			return "assistant"
		}
		if role == "" {
			return "user"
		}
	}
	return role
}

func newMessage(protocol string, m Msg) map[string]any {
	role := m.Role
	if role != "assistant" {
		role = "user"
	}
	switch protocol {
	case ProtoGemini:
		if role == "assistant" {
			role = "model"
		}
		return map[string]any{"role": role, "parts": []any{map[string]any{"text": m.Text}}}
	case ProtoResponses:
		return map[string]any{"type": "message", "role": role, "content": m.Text}
	}
	return map[string]any{"role": role, "content": m.Text}
}

// isUserText 判断一条消息是不是带文本的用户消息。只含工具结果的用户消息不算,
// 在它前面插入内容会拆开 tool_use 与 tool_result 的配对。
func isUserText(protocol string, m map[string]any) bool {
	return normRole(protocol, str(m["role"])) == "user" && hasTextPart(m[contentKey(protocol)])
}

func applyMessages(protocol string, doc map[string]any, op MessagesOp) {
	key := messageKey(protocol)
	list := asList(doc[key])
	if s, ok := doc[key].(string); ok && protocol == ProtoResponses {
		list = []any{map[string]any{"type": "message", "role": "user", "content": s}}
	}
	build := func(ms []Msg) []any {
		out := make([]any, len(ms))
		for i, m := range ms {
			out[i] = newMessage(protocol, m)
		}
		return out
	}
	if lu := op.LastUser; lu != nil {
		if i := lastIndex(list, func(m map[string]any) bool { return isUserText(protocol, m) }); i >= 0 {
			m := asMap(list[i])
			ck, role := contentKey(protocol), "user"
			if lu.Prefix != "" {
				m[ck] = addPrefix(protocol, role, m[ck], lu.Prefix)
			}
			if lu.Suffix != "" {
				m[ck] = addSuffix(protocol, role, m[ck], lu.Suffix)
			}
		}
	}
	if len(op.BeforeLastUser) > 0 {
		if i := lastIndex(list, func(m map[string]any) bool { return isUserText(protocol, m) }); i >= 0 {
			list = insertAt(list, i, build(op.BeforeLastUser)...)
		}
	}
	if len(op.Prepend) > 0 {
		at := 0
		if protocol == ProtoChat || protocol == ProtoResponses {
			for at < len(list) && isSystemRole(str(asMap(list[at])["role"])) {
				at++
			}
		}
		list = insertAt(list, at, build(op.Prepend)...)
	}
	if len(op.Append) > 0 {
		list = append(list, build(op.Append)...)
	}
	if list != nil {
		doc[key] = list
	}
}

func firstIndex(l []any, f func(map[string]any) bool) int {
	for i, x := range l {
		if m := asMap(x); m != nil && f(m) {
			return i
		}
	}
	return -1
}

func lastIndex(l []any, f func(map[string]any) bool) int {
	for i := len(l) - 1; i >= 0; i-- {
		if m := asMap(l[i]); m != nil && f(m) {
			return i
		}
	}
	return -1
}

func insertAt(l []any, i int, items ...any) []any {
	out := make([]any, 0, len(l)+len(items))
	out = append(out, l[:i]...)
	out = append(out, items...)
	return append(out, l[i:]...)
}

// ---- 脱敏 -------------------------------------------------------------------

func compileRules(rules []RedactRule) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, len(rules))
	for i, r := range rules {
		if r.Pattern == "" {
			return nil, errors.New("redact 的 pattern 不能为空")
		}
		flags := ""
		for _, f := range r.Flags {
			switch f {
			case 'i', 'm', 's':
				flags += string(f)
			case 'g', 'u':
			default:
				return nil, fmt.Errorf("redact 不支持标志 %q", f)
			}
		}
		pat := r.Pattern
		if flags != "" {
			pat = "(?" + flags + ")" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("redact 的正则无效:%v", err)
		}
		out[i] = re
	}
	return out, nil
}

// 脱敏只处理这些顶层字段,不碰工具定义和参数。
var redactRoots = map[string][]string{
	ProtoChat:      {"messages"},
	ProtoResponses: {"instructions", "input"},
	ProtoAnthropic: {"system", "messages"},
	ProtoGemini:    {"systemInstruction", "system_instruction", "contents"},
}

// 这些子树是工具参数或二进制内容,不脱敏。
var redactSkip = map[string]bool{
	"tool_calls": true, "arguments": true, "functionCall": true, "functionResponse": true,
	"image_url": true, "source": true, "inline_data": true, "inlineData": true, "image": true, "file": true,
}

func redact(protocol string, doc map[string]any, rules []RedactRule) error {
	res, err := compileRules(rules)
	if err != nil {
		return err
	}
	fn := func(s string) string {
		for i, re := range res {
			s = re.ReplaceAllString(s, rules[i].Replace)
		}
		return s
	}
	for _, root := range redactRoots[protocol] {
		if v, ok := doc[root]; ok {
			doc[root] = redactValue(v, fn, root)
		}
	}
	return nil
}

func redactValue(v any, fn func(string) string, key string) any {
	switch t := v.(type) {
	case string:
		switch key {
		case "text", "content", "output", "instructions", "system", "input", "messages", "contents":
			return fn(t)
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactValue(t[i], fn, key)
		}
		return t
	case map[string]any:
		for k, x := range t {
			if redactSkip[k] {
				continue
			}
			// Anthropic 的 tool_use.input 是工具参数对象,字符串形式的 input(Responses)才是正文
			if k == "input" {
				if _, isMap := x.(map[string]any); isMap {
					continue
				}
			}
			t[k] = redactValue(x, fn, k)
		}
		return t
	}
	return v
}

// ---- 参数 -------------------------------------------------------------------

func applyParams(protocol string, doc map[string]any, op ParamsOp) {
	target := doc
	if protocol == ProtoGemini {
		gc := asMap(doc["generationConfig"])
		if gc == nil {
			gc = map[string]any{}
		}
		doc["generationConfig"] = gc
		target = gc
	}
	for k, v := range op.Set {
		if protocol != ProtoGemini && protectedParams[k] {
			continue
		}
		target[k] = v
	}
	for _, k := range op.Delete {
		if protocol != ProtoGemini && protectedParams[k] {
			continue
		}
		delete(target, k)
	}
}

// ---- 工具 -------------------------------------------------------------------

func toolNames(protocol string, doc map[string]any) []string {
	names := []string{}
	for _, x := range asList(doc["tools"]) {
		t := asMap(x)
		switch protocol {
		case ProtoGemini:
			for _, d := range asList(firstOf(t, "functionDeclarations", "function_declarations")) {
				names = append(names, str(asMap(d)["name"]))
			}
		case ProtoChat:
			if n := str(asMap(t["function"])["name"]); n != "" {
				names = append(names, n)
			}
		default:
			if n := str(t["name"]); n != "" {
				names = append(names, n)
			} else if n := str(asMap(t["function"])["name"]); n != "" {
				names = append(names, n)
			} else if n := str(t["type"]); n != "" {
				names = append(names, n)
			}
		}
	}
	return names
}

func newToolDef(protocol string, t ToolDef) map[string]any {
	params := t.Parameters
	if params == nil {
		params = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	switch protocol {
	case ProtoChat:
		return map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": params}}
	case ProtoResponses:
		return map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": params}
	case ProtoAnthropic:
		return map[string]any{"name": t.Name, "description": t.Description, "input_schema": params}
	}
	return map[string]any{"name": t.Name, "description": t.Description, "parameters": params}
}

func applyTools(protocol string, doc map[string]any, op ToolsOp) {
	list := asList(doc["tools"])
	remove := map[string]bool{}
	for _, n := range op.Remove {
		remove[n] = true
	}
	if len(remove) > 0 {
		kept := make([]any, 0, len(list))
		for _, x := range list {
			t := asMap(x)
			if protocol == ProtoGemini {
				decls := asList(firstOf(t, "functionDeclarations", "function_declarations"))
				left := make([]any, 0, len(decls))
				for _, d := range decls {
					if !remove[str(asMap(d)["name"])] {
						left = append(left, d)
					}
				}
				if len(left) == 0 && len(decls) > 0 {
					continue
				}
				if len(decls) > 0 {
					delete(t, "function_declarations")
					t["functionDeclarations"] = left
				}
				kept = append(kept, t)
				continue
			}
			name := str(t["name"])
			if name == "" {
				name = str(asMap(t["function"])["name"])
			}
			if !remove[name] {
				kept = append(kept, x)
			}
		}
		list = kept
	}
	have := map[string]bool{}
	for _, n := range toolNames(protocol, map[string]any{"tools": list}) {
		have[n] = true
	}
	var add []any
	var decls []any
	for _, t := range op.Add {
		if t.Name == "" || have[t.Name] {
			continue
		}
		have[t.Name] = true
		if protocol == ProtoGemini {
			decls = append(decls, newToolDef(protocol, t))
		} else {
			add = append(add, newToolDef(protocol, t))
		}
	}
	if len(decls) > 0 {
		add = append(add, map[string]any{"functionDeclarations": decls})
	}
	list = append(list, add...)
	if len(list) == 0 {
		delete(doc, "tools")
		delete(doc, "tool_choice")
		return
	}
	doc["tools"] = list
}

// ParseOps 把脚本返回的对象解析成操作。
func ParseOps(v map[string]any) (Ops, error) {
	raw := map[string]any{}
	for _, k := range []string{"system", "messages", "redact", "params", "tools"} {
		if x, ok := v[k]; ok {
			raw[k] = x
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return Ops{}, err
	}
	var ops Ops
	if err := json.Unmarshal(b, &ops); err != nil {
		return Ops{}, fmt.Errorf("prompt 返回值格式不对:%v", err)
	}
	return ops, nil
}
