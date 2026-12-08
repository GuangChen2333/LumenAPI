package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
)

// 自定义额度脚本:管理员用 TypeScript 写一个函数,返回当前密钥的剩余额度(美元)。
//
//	export default async function ({ baseUrl, apiKey }) {
//	  const res = await fetch(`${baseUrl}/api/usage`, { headers: { Authorization: `Bearer ${apiKey}` } })
//	  const data = await res.json()
//	  return { remaining: Number(data.balance) }   // 不限额时返回 { unlimited: true }
//	}
//
// 脚本在 goja 沙箱里运行:没有文件、进程、模块和定时器,只有 fetch 与 console。
const (
	maxScriptBytes    = 64 << 10
	maxScriptRequests = 5
	maxScriptBody     = 1 << 20
	maxLogLines       = 50
	maxLogLineLen     = 500
)

// scriptTimeout 是整个脚本(含其发出的请求)的执行时限,测试里会缩短。
var scriptTimeout = 15 * time.Second

var scriptHTTP = &http.Client{Timeout: 10 * time.Second}

// CompileScript 把 TypeScript 转成 JavaScript,语法错误时返回带行号的信息。
func CompileScript(ts string) (string, error) {
	if strings.TrimSpace(ts) == "" {
		return "", errors.New("脚本不能为空")
	}
	if len(ts) > maxScriptBytes {
		return "", fmt.Errorf("脚本不能超过 %d KB", maxScriptBytes>>10)
	}
	res := api.Transform(ts, api.TransformOptions{Loader: api.LoaderTS, Format: api.FormatCommonJS, Target: api.ES2017})
	if len(res.Errors) > 0 {
		e := res.Errors[0]
		if e.Location != nil {
			return "", fmt.Errorf("第 %d 行:%s", e.Location.Line, e.Text)
		}
		return "", errors.New(e.Text)
	}
	return string(res.Code), nil
}

// ScriptRun 是一次脚本运行的结果。
type ScriptRun struct {
	Balance  *Balance
	Logs     []string
	Duration time.Duration
}

// RunBalanceScript 运行额度脚本。无论成败都会返回已收集的日志和耗时。
func RunBalanceScript(ctx context.Context, source, baseURL, apiKey string) (ScriptRun, error) {
	started := time.Now()
	run := ScriptRun{}
	finish := func(err error) (ScriptRun, error) {
		run.Duration = time.Since(started)
		return run, err
	}

	js, err := CompileScript(source)
	if err != nil {
		return finish(err)
	}

	vm := goja.New()
	logs := &logBuffer{}
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	installConsole(vm, logs)
	installFetch(ctx, vm)

	stop := time.AfterFunc(scriptTimeout, func() { vm.Interrupt("timeout") })
	defer stop.Stop()
	go func() { // 请求被取消时中断脚本
		<-ctx.Done()
		vm.Interrupt("canceled")
	}()

	value, err := callDefault(vm, js, map[string]any{"baseUrl": baseURL, "apiKey": apiKey})
	run.Logs = logs.lines()
	if err != nil {
		return finish(err)
	}
	b, err := parseBalance(value)
	if err != nil {
		return finish(err)
	}
	run.Balance = b
	return finish(nil)
}

// callDefault 执行脚本并调用 export default 的函数,返回它(或其 Promise)的结果。
func callDefault(vm *goja.Runtime, js string, input map[string]any) (any, error) {
	if _, err := vm.RunString("var module={exports:{}};var exports=module.exports;\n" + js); err != nil {
		return nil, scriptError(err)
	}
	exports := vm.Get("module").ToObject(vm).Get("exports")
	var entry goja.Value = exports
	if obj, ok := exports.(*goja.Object); ok {
		if d := obj.Get("default"); d != nil && !goja.IsUndefined(d) {
			entry = d
		}
	}
	fn, ok := goja.AssertFunction(entry)
	if !ok {
		return nil, errors.New("脚本需要 export default 一个函数")
	}
	ret, err := fn(goja.Undefined(), vm.ToValue(input))
	if err != nil {
		return nil, scriptError(err)
	}
	if p, ok := ret.Export().(*goja.Promise); ok {
		switch p.State() {
		case goja.PromiseStateFulfilled:
			return p.Result().Export(), nil
		case goja.PromiseStateRejected:
			return nil, fmt.Errorf("脚本抛出错误:%s", describe(p.Result()))
		default:
			return nil, errors.New("脚本没有在时限内返回结果(不支持 setTimeout 等异步等待)")
		}
	}
	return ret.Export(), nil
}

func scriptError(err error) error {
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		if fmt.Sprint(interrupted.Value()) == "canceled" {
			return errors.New("脚本被取消")
		}
		return fmt.Errorf("脚本执行超过 %s,已中断", scriptTimeout)
	}
	var exc *goja.Exception
	if errors.As(err, &exc) {
		return fmt.Errorf("脚本抛出错误:%s", describe(exc.Value()))
	}
	return err
}

func describe(v goja.Value) string {
	if o, ok := v.(*goja.Object); ok {
		if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
			return m.String()
		}
	}
	return v.String()
}

func parseBalance(v any) (*Balance, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("脚本需要返回对象,例如 { remaining: 12.5 } 或 { unlimited: true }")
	}
	if u, _ := m["unlimited"].(bool); u {
		return &Balance{Unlimited: true}, nil
	}
	remaining, ok := toFloat(m["remaining"])
	if !ok || math.IsNaN(remaining) || math.IsInf(remaining, 0) {
		return nil, errors.New("返回值里的 remaining 必须是有限的数字(美元)")
	}
	return &Balance{Remaining: remaining}, nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

// ---- 沙箱环境 ---------------------------------------------------------------

type logBuffer struct {
	mu sync.Mutex
	ls []string
}

func (b *logBuffer) add(parts []goja.Value) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.ls) >= maxLogLines {
		return
	}
	strs := make([]string, len(parts))
	for i, p := range parts {
		if o, ok := p.(*goja.Object); ok {
			if raw, err := json.Marshal(o.Export()); err == nil {
				strs[i] = string(raw)
				continue
			}
		}
		strs[i] = p.String()
	}
	line := strings.Join(strs, " ")
	if len(line) > maxLogLineLen {
		line = line[:maxLogLineLen] + "…"
	}
	b.ls = append(b.ls, line)
}

func (b *logBuffer) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.ls...)
}

func installConsole(vm *goja.Runtime, logs *logBuffer) {
	console := vm.NewObject()
	for _, name := range []string{"log", "info", "warn", "error", "debug"} {
		_ = console.Set(name, func(call goja.FunctionCall) goja.Value {
			logs.add(call.Arguments)
			return goja.Undefined()
		})
	}
	_ = vm.Set("console", console)
}

// installFetch 提供同步实现的 fetch:返回的对象带 status、ok、headers、text()、json()。
// 返回的函数把请求计数清零:额度脚本每次运行一个新沙箱,插件的沙箱会被复用,所以每次钩子调用前要清零。
func installFetch(ctx context.Context, vm *goja.Runtime) (reset func()) {
	requests := 0
	reset = func() { requests = 0 }
	_ = vm.Set("fetch", func(call goja.FunctionCall) goja.Value {
		requests++
		if requests > maxScriptRequests {
			panic(vm.NewGoError(fmt.Errorf("一次脚本最多发起 %d 个请求", maxScriptRequests)))
		}
		raw := call.Argument(0).String()
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			panic(vm.NewGoError(fmt.Errorf("fetch 只支持 http 和 https 地址:%q", raw)))
		}
		method, body := http.MethodGet, ""
		headers := http.Header{}
		if init, ok := call.Argument(1).Export().(map[string]any); ok {
			if m, ok := init["method"].(string); ok && m != "" {
				method = strings.ToUpper(m)
			}
			if h, ok := init["headers"].(map[string]any); ok {
				for k, v := range h {
					headers.Set(k, fmt.Sprint(v))
				}
			}
			switch b := init["body"].(type) {
			case string:
				body = b
			case nil:
			default:
				enc, _ := json.Marshal(b)
				body = string(enc)
				if headers.Get("Content-Type") == "" {
					headers.Set("Content-Type", "application/json")
				}
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(body))
		if err != nil {
			panic(vm.NewGoError(err))
		}
		req.Header = headers
		resp, err := scriptHTTP.Do(req)
		if err != nil {
			panic(vm.NewGoError(fmt.Errorf("请求失败:%v", simplify(err))))
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxScriptBody+1))
		if err != nil || len(data) > maxScriptBody {
			panic(vm.NewGoError(errors.New("响应读取失败或超过 1 MB")))
		}
		return responseObject(vm, resp, string(data))
	})
	return reset
}

func simplify(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func responseObject(vm *goja.Runtime, resp *http.Response, body string) goja.Value {
	headers := map[string]string{}
	for k, v := range resp.Header {
		headers[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	obj := vm.NewObject()
	_ = obj.Set("status", resp.StatusCode)
	_ = obj.Set("ok", resp.StatusCode >= 200 && resp.StatusCode < 300)
	_ = obj.Set("headers", headers)
	_ = obj.Set("text", func() string { return body })
	_ = obj.Set("json", func() goja.Value {
		var v any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			panic(vm.NewTypeError("响应不是有效的 JSON"))
		}
		return vm.ToValue(v)
	})
	return obj
}
