/// <reference path="../lumen.d.ts" />

// 上游变得不可用或余额偏低时,向一个 webhook 发通知(格式适配飞书、企业微信这类 {text} 接口前先改一下)。

export const meta: LumenMeta = {
  name: '上游告警',
  permissions: ['fetch'],
  config: {
    webhook: { type: 'string', label: 'Webhook 地址', default: '' },
  },
}

function notify(url: string, text: string) {
  if (url) fetch(url, { method: 'POST', body: { text } })
}

const plugin: LumenPlugin = {
  event(ctx) {
    if (ctx.type === 'upstream.status_changed' && ctx.data.to === 'bad') {
      notify(ctx.config.webhook, `上游「${ctx.data.name}」不可用了`)
    } else if (ctx.type === 'upstream.status_changed' && ctx.data.from === 'bad' && ctx.data.to === 'ok') {
      notify(ctx.config.webhook, `上游「${ctx.data.name}」恢复了`)
    } else if (ctx.type === 'upstream.balance_low') {
      notify(ctx.config.webhook, `上游「${ctx.data.name}」余额只剩 $${ctx.data.balance.toFixed(2)}`)
    }
  },
}

export default plugin
