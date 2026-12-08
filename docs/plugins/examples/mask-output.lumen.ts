/// <reference path="../lumen.d.ts" />

// 把回复里的指定词换成 ***。流式用 delta,非流式用 completion。
// 注意:delta 的改写不跨事件,一个词被切在两个增量里时流式匹配不到。

export const meta: LumenMeta = {
  name: '输出屏蔽词',
  config: {
    words: { type: 'string', label: '屏蔽词(逗号分隔)', default: '' },
  },
}

function mask(text: string, words: string): string {
  let out = text
  for (const w of words.split(',').map((s) => s.trim()).filter(Boolean)) out = out.split(w).join('***')
  return out
}

const plugin: LumenPlugin = {
  delta(ctx) {
    if (ctx.kind !== 'text') return
    const text = mask(ctx.text, ctx.config.words)
    if (text !== ctx.text) return { text }
  },

  completion(ctx) {
    if (ctx.stream) return
    const text = mask(ctx.text, ctx.config.words)
    if (text !== ctx.text) return { text }
  },
}

export default plugin
