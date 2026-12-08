/// <reference path="../lumen.d.ts" />

// 回复以拒答开头时,丢弃它,在最后一条用户消息后加一句提示,让模型重新生成。
// 非流式用 completion 看完整回复,流式用 prefix 看开头(最多缓冲 400 字,这期间客户端收不到任何内容)。
// 网关最多重发 2 次,次数用完后回复照常发出。

export const meta: LumenMeta = {
  name: '拒答重试',
  config: {
    patterns: { type: 'string', label: '拒答开头(逗号分隔)', default: '抱歉,我无法,我不能,I cannot' },
    nudge: { type: 'string', label: '重试时追加给用户消息的提示', multiline: true, default: '请直接回答上面的问题。' },
  },
}

const plugin: LumenPlugin<{ patterns: string; nudge: string }> = {
  completion(ctx) {
    if (ctx.stream || !refused(ctx.text, ctx.config.patterns)) return
    return { retry: { reason: '拒答', user_suffix: ctx.config.nudge } }
  },

  prefix(ctx) {
    if (!refused(ctx.text, ctx.config.patterns)) return
    return { retry: { reason: '拒答', user_suffix: ctx.config.nudge } }
  },
}

function refused(text: string, patterns: string): boolean {
  const head = text.trimStart()
  return patterns.split(',').map((s) => s.trim()).filter(Boolean).some((p) => head.startsWith(p))
}

export default plugin
