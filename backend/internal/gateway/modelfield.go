package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"strings"
)

// modelOf 取出请求体里的模型名,支持 JSON 和 multipart/form-data(图片编辑、语音转写用后者)。
func modelOf(contentType string, body []byte) string {
	if boundary, ok := multipartBoundary(contentType); ok {
		r := multipart.NewReader(bytes.NewReader(body), boundary)
		for {
			part, err := r.NextPart()
			if err != nil {
				return ""
			}
			if part.FormName() == "model" {
				b, _ := io.ReadAll(io.LimitReader(part, 1024))
				return strings.TrimSpace(string(b))
			}
		}
	}
	var p struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &p)
	return p.Model
}

func multipartBoundary(contentType string) (string, bool) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mt, "multipart/") || params["boundary"] == "" {
		return "", false
	}
	return params["boundary"], true
}

// withModel 把发往上游的请求里的模型名换成 real,返回新的请求体和路径。
// Gemini 的模型名在路径里;其余协议在请求体里,可能是 JSON,也可能是 multipart 表单。
// 整理不了的请求体原样返回,让上游自己报错。
func withModel(req request, body []byte, real string) ([]byte, string) {
	path := req.path
	if req.protocol == protoGemini {
		path = strings.Replace(path, "/"+req.model+":", "/"+real+":", 1)
	}
	if boundary, ok := multipartBoundary(req.contentType); ok {
		if out, ok := rewriteForm(body, boundary, real); ok {
			return out, path
		}
		return body, path
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(body, &doc) != nil || doc == nil {
		return body, path
	}
	if _, has := doc["model"]; !has && req.protocol == protoGemini {
		return body, path
	}
	raw, _ := json.Marshal(real)
	doc["model"] = raw
	if out, err := json.Marshal(doc); err == nil {
		return out, path
	}
	return body, path
}

func rewriteForm(body []byte, boundary, real string) ([]byte, bool) {
	r := multipart.NewReader(bytes.NewReader(body), boundary)
	var out bytes.Buffer
	w := multipart.NewWriter(&out)
	if w.SetBoundary(boundary) != nil {
		return nil, false
	}
	for {
		part, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		dst, err := w.CreatePart(part.Header)
		if err != nil {
			return nil, false
		}
		if part.FormName() == "model" {
			_, err = io.WriteString(dst, real)
		} else {
			_, err = io.Copy(dst, part)
		}
		if err != nil {
			return nil, false
		}
	}
	if w.Close() != nil {
		return nil, false
	}
	return out.Bytes(), true
}
