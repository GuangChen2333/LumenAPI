/// <reference path="../lumen.d.ts" />

// 按模型累计 token 用量,存在 kv 里,可以在插件的"日志与存储"里查看。
// finish 钩子在请求结束后异步执行,不会拖慢响应。

export const meta: LumenMeta = {
  name: 'Token 计数',
  permissions: ['kv'],
}

const plugin: LumenPlugin = {
  finish(ctx) {
    if (ctx.status >= 400) return
    kv.incr(`tokens:${ctx.model}`, ctx.inputTokens + ctx.outputTokens)
    kv.incr('requests')
  },
}

export default plugin
