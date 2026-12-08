package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// 客户端协议名,与网关入口使用的名字一致。
const (
	ProtoChat      = "openai-chat"
	ProtoResponses = "responses"
	ProtoAnthropic = "anthropic"
	ProtoGemini    = "gemini"
)

func decodeObject(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("请求体不是 JSON 对象")
	}
	return m, nil
}

func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// joinText 把注入文本和原文用空行隔开。
func joinText(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n\n" + b
}

// isTextPart 判断一个内容片段是否带文本(Chat 的 text、Responses 的 input_text/output_text、Anthropic 的 text、Gemini 的 {text})。
func isTextPart(p map[string]any) bool {
	_, ok := p["text"].(string)
	return ok && p["thought"] != true
}

// textOf 取出内容里的文本。字符串直接返回,片段数组把文本片段用换行拼起来,图片等记为占位符。
func textOf(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, x := range c {
			p := asMap(x)
			switch {
			case p == nil:
			case isTextPart(p):
				parts = append(parts, str(p["text"]))
			case isImagePart(p):
				parts = append(parts, "[image]")
			case p["type"] == "tool_result":
				if t := textOf(p["content"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func isImagePart(p map[string]any) bool {
	switch str(p["type"]) {
	case "image", "image_url", "input_image":
		return true
	}
	_, a := p["inlineData"]
	_, b := p["inline_data"]
	return a || b
}

// textPart 新建一个文本片段。
func textPart(protocol, role, text string) map[string]any {
	switch protocol {
	case ProtoGemini:
		return map[string]any{"text": text}
	case ProtoResponses:
		if role == "assistant" {
			return map[string]any{"type": "output_text", "text": text}
		}
		return map[string]any{"type": "input_text", "text": text}
	}
	return map[string]any{"type": "text", "text": text}
}

// addPrefix 在内容前面加文本:字符串直接拼接,数组则在第一个文本片段之前插入一个新片段(没有文本片段时放在末尾)。
func addPrefix(protocol, role string, content any, text string) any {
	switch c := content.(type) {
	case nil:
		return text
	case string:
		return joinText(text, c)
	case []any:
		at := len(c)
		for i, x := range c {
			if p := asMap(x); p != nil && isTextPart(p) {
				at = i
				break
			}
		}
		out := make([]any, 0, len(c)+1)
		out = append(out, c[:at]...)
		out = append(out, textPart(protocol, role, text))
		return append(out, c[at:]...)
	}
	return content
}

// addSuffix 在内容后面加文本:字符串直接拼接,数组则在末尾追加一个新片段。
func addSuffix(protocol, role string, content any, text string) any {
	switch c := content.(type) {
	case nil:
		return text
	case string:
		return joinText(c, text)
	case []any:
		return append(append([]any{}, c...), textPart(protocol, role, text))
	}
	return content
}
