/// <reference path="../lumen.d.ts" />

// 模型别名:客户端写 fast,实际请求 gpt-5-mini。每行一条,格式 别名=真实模型。

export const meta: LumenMeta = {
  name: '模型别名',
  config: {
    aliases: { type: 'string', label: '别名(每行 别名=真实模型)', multiline: true, default: 'fast=gpt-5-mini\nsmart=claude-sonnet-5-5' },
  },
}

function parse(text: string): Record<string, string> {
  const map: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const [from, to] = line.split('=').map((s) => s.trim())
    if (from && to) map[from] = to
  }
  return map
}

const plugin: LumenPlugin = {
  request(ctx) {
    const to = parse(ctx.config.aliases ?? '')[ctx.model]
    if (to) return { model: to }
  },

  // 让 /v1/models 里也能看到别名
  models(ctx) {
    return { models: ctx.models.concat(Object.keys(parse(ctx.config.aliases ?? ''))) }
  },
}

export default plugin
