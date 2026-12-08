/// <reference path="../lumen.d.ts" />

// 给每个请求的系统提示末尾追加一段话。
// 用 append 而不是 prepend:Anthropic 的提示词缓存依赖前缀,往前面插会让缓存失效。

export const meta: LumenMeta = {
  name: '系统提示追加',
  config: {
    text: { type: 'string', label: '追加的内容', multiline: true, default: '回答尽量简洁。' },
  },
}

const plugin: LumenPlugin = {
  prompt(ctx) {
    if (!ctx.config.text) return
    return { system: { append: ctx.config.text } }
  },
}

export default plugin
