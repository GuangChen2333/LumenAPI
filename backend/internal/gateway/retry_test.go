package gateway

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/plugin"
	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/usage"
)

// retryPlugin 在回复里出现"抱歉"时要求重新生成,并把判定原因写进 reason。
const retryPlugin = `
export default {
  prefix(ctx) {
    if (ctx.text.includes('抱歉')) return { retry: { reason: ctx.trigger + ':' + ctx.retries, user_suffix: '请直接回答。' } }
  },
  completion(ctx) {
    if (ctx.text.includes('抱歉')) return { retry: { reason: 'body', user_suffix: '请直接回答。' } }
  },
}`

const chatReq = `{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"q"}]}`

func testPipe(t *testing.T, retries int, stream bool) *outPipe {
	t.Helper()
	mgr, err := plugin.NewManager(nil).Isolated(retryPlugin, 1, "p", nil, store.PluginMatch{})
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{plugins: mgr, loc: time.UTC}
	req := request{
		protocol: protoChat, model: "gpt-5", stream: stream, body: []byte(chatReq), retries: retries,
		scope: plugin.Scope{KeyID: 1, Model: "gpt-5", Protocol: protoChat},
	}
	return g.pipe(req, &store.Upstream{ID: 1, Name: "u", Label: "u", FlatMultiplier: 1}, 200)
}

func chatDelta(text string) sseEvent {
	return sseEvent{Data: fmt.Sprintf(`{"choices":[{"index":0,"delta":{"content":%q},"finish_reason":null}]}`, text)}
}

var (
	chatRole   = sseEvent{Data: `{"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`}
	chatFinish = sseEvent{Data: `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`}
	chatDone   = sseEvent{Data: "[DONE]"}
)

func usageTokens(in, out int64) usage.Tokens { return usage.Tokens{Input: in, Output: out} }

func feedAll(t *testing.T, gt *gate, evs ...sseEvent) (out []sseEvent, rg *regen) {
	t.Helper()
	for _, ev := range evs {
		o, r := gt.feed(context.Background(), ev)
		out = append(out, o...)
		if r != nil {
			return out, r
		}
	}
	return out, nil
}

func TestGateHoldsEverythingUntilFinishThenReleases(t *testing.T) {
	gt := testPipe(t, 0, true).gate()
	out, rg := feedAll(t, gt, chatRole, chatDelta("好的,"), chatDelta("这是答案"))
	if len(out) != 0 || rg != nil {
		t.Fatalf("判定前不应写出任何事件: %d %+v", len(out), rg)
	}
	out, rg = feedAll(t, gt, chatFinish, chatDone)
	if rg != nil || len(out) != 5 {
		t.Fatalf("放行时缓冲和后续一起输出: %d %+v", len(out), rg)
	}
	if out[0].Data != chatRole.Data || out[4].Data != "[DONE]" {
		t.Errorf("顺序不对: %+v", out)
	}
}

func TestGateDropsBufferAndRetriesAtFinish(t *testing.T) {
	p := testPipe(t, 0, true)
	out, rg := feedAll(t, p.gate(), chatRole, chatDelta("抱歉,"), chatDelta("我不能"), chatFinish)
	if len(out) != 0 || rg == nil {
		t.Fatalf("应整体丢弃并要求重发: %d %+v", len(out), rg)
	}
	if rg.retry.Reason != "finish:0" {
		t.Errorf("ctx.trigger 与 ctx.retries: %q", rg.retry.Reason)
	}
	if !strings.Contains(string(rg.body), "q\\n\\n请直接回答。") {
		t.Errorf("重发的请求体应带提示: %s", rg.body)
	}
}

func TestGateDecidesAtLengthWithoutWaitingForFinish(t *testing.T) {
	gt := testPipe(t, 1, true).gate()
	evs := []sseEvent{chatRole, chatDelta("抱歉")}
	for i := 0; i < plugin.PrefixChars/10+1; i++ {
		evs = append(evs, chatDelta(strings.Repeat("长", 10)))
	}
	out, rg := feedAll(t, gt, evs...)
	if len(out) != 0 || rg == nil || rg.retry.Reason != "length:1" {
		t.Fatalf("缓冲满就判定,不必等结束: %d %+v", len(out), rg)
	}
}

func TestGateReleasesOnLengthAndPassesLaterEventsThrough(t *testing.T) {
	gt := testPipe(t, 0, true).gate()
	evs := []sseEvent{chatRole}
	for i := 0; i < plugin.PrefixChars/10+1; i++ {
		evs = append(evs, chatDelta(strings.Repeat("好", 10)))
	}
	out, rg := feedAll(t, gt, evs...)
	if rg != nil || len(out) != len(evs) {
		t.Fatalf("放行时输出缓冲的全部事件: %d/%d %+v", len(out), len(evs), rg)
	}
	next, rg := gt.feed(context.Background(), chatDelta("后面的内容抱歉"))
	if rg != nil || len(next) != 1 {
		t.Errorf("判定之后的事件直接通过,不再询问插件: %d %+v", len(next), rg)
	}
}

func TestGateDecidesOnToolCall(t *testing.T) {
	gt := testPipe(t, 0, true).gate()
	call := sseEvent{Data: `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"f","arguments":"{}"}}]}}]}`}
	out, rg := feedAll(t, gt, chatRole, chatDelta("抱歉"), call)
	if len(out) != 0 || rg == nil || rg.retry.Reason != "tool_call:0" {
		t.Errorf("%d %+v", len(out), rg)
	}
}

func TestGateEndJudgesStreamsWithoutFinish(t *testing.T) {
	gt := testPipe(t, 0, true).gate()
	if out, rg := feedAll(t, gt, chatRole, chatDelta("抱歉")); len(out) != 0 || rg != nil {
		t.Fatal("还没到判定点")
	}
	if out, rg := gt.end(context.Background()); len(out) != 0 || rg == nil || rg.retry.Reason != "end:0" {
		t.Errorf("流提前结束也要判定: %d %+v", len(out), rg)
	}
	empty := testPipe(t, 0, true).gate()
	if out, rg := empty.end(context.Background()); out != nil || rg != nil {
		t.Errorf("没有任何事件时不询问插件: %v %+v", out, rg)
	}
}

func TestGateFlushReleasesBufferedEventsWithoutAsking(t *testing.T) {
	gt := testPipe(t, 0, true).gate()
	feedAll(t, gt, chatRole, chatDelta("抱歉"))
	if out := gt.flush(); len(out) != 2 {
		t.Errorf("上游中断时已收到的内容照常给客户端: %d", len(out))
	}
}

func TestNoGateWhenRetriesExhaustedOrNotStreaming(t *testing.T) {
	if testPipe(t, maxRetries, true).gate() != nil {
		t.Error("重试次数用完后不再缓冲")
	}
	if testPipe(t, 0, false).gate() != nil {
		t.Error("非流式请求没有 prefix 缓冲")
	}
}

func TestBodyRetryAndExhaustion(t *testing.T) {
	raw := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"抱歉,不行"},"finish_reason":"stop"}]}`)

	p := testPipe(t, 0, false)
	out, halt, rg := p.body(context.Background(), raw)
	if halt != nil || out != nil || rg == nil || rg.retry.Reason != "body" {
		t.Fatalf("%s %+v %+v", out, halt, rg)
	}
	if !strings.Contains(string(rg.body), "q\\n\\n请直接回答。") {
		t.Errorf("%s", rg.body)
	}

	out, _, rg = testPipe(t, maxRetries, false).body(context.Background(), raw)
	if rg != nil || string(out) != string(raw) {
		t.Errorf("次数用完后回复照常发出: %s %+v", out, rg)
	}
}

func TestRegeneratedAccumulatesUsageAndCounts(t *testing.T) {
	req := request{body: []byte("a"), retries: 0}
	req = req.regenerated(&regen{body: []byte("b"), used: usageTokens(10, 5)})
	req = req.regenerated(&regen{body: []byte("c"), used: usageTokens(20, 7)})
	if req.retries != 2 || string(req.body) != "c" {
		t.Errorf("%d %s", req.retries, req.body)
	}
	if got := req.withCarry(usageTokens(1, 1)); got.Input != 31 || got.Output != 13 {
		t.Errorf("被丢弃回复的用量并入最终记录: %+v", got)
	}
	began := time.Now().Add(-3 * time.Second)
	req.began = began
	if d := req.elapsed(time.Now(), time.Now()); d < 3*time.Second {
		t.Errorf("耗时从第一次尝试算起: %v", d)
	}
}
