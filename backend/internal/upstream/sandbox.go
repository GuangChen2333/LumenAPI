package upstream

import (
	"context"
	"time"

	"github.com/dop251/goja"
)

// Sandbox 是脚本共用的 goja 沙箱:只有 console 和同步 fetch,没有文件、进程和定时器。
// 额度脚本与插件都在其中运行。
type Sandbox struct {
	VM         *goja.Runtime
	logs       *logBuffer
	resetFetch func()
}

// NewSandbox 创建沙箱。fetch 随 ctx 取消而中断。
func NewSandbox(ctx context.Context) *Sandbox {
	vm := goja.New()
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	logs := &logBuffer{}
	installConsole(vm, logs)
	reset := installFetch(ctx, vm)
	return &Sandbox{VM: vm, logs: logs, resetFetch: reset}
}

// Logs 取出并清空到目前为止收集的 console 输出。
func (s *Sandbox) Logs() []string {
	out := s.logs.lines()
	s.logs.mu.Lock()
	s.logs.ls = nil
	s.logs.mu.Unlock()
	return out
}

// ResetRequests 把 fetch 的请求计数清零,复用沙箱时在每次调用前执行。
func (s *Sandbox) ResetRequests() { s.resetFetch() }

// Interrupt 立即中断正在运行的脚本。
func (s *Sandbox) Interrupt(reason string) { s.VM.Interrupt(reason) }

// ClearInterrupt 清除中断标记,让同一个沙箱可以继续使用。
func (s *Sandbox) ClearInterrupt() { s.VM.ClearInterrupt() }

// Limit 在 d 之后中断脚本,返回的函数用来取消计时。
func (s *Sandbox) Limit(d time.Duration) (stop func()) {
	t := time.AfterFunc(d, func() { s.VM.Interrupt("timeout") })
	return func() { t.Stop() }
}

// DescribeError 把 goja 抛出的错误整理成可读文字。
func DescribeError(err error) error { return scriptError(err) }

// Describe 返回 JS 值(通常是异常对象)的可读文字。
func Describe(v goja.Value) string { return describe(v) }
