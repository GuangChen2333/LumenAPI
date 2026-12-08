/// <reference path="../lumen.d.ts" />

// 每个密钥每分钟最多 N 次请求,超过返回 429。
// 计数放在 kv 里,键带 120 秒过期时间,不会越积越多。
// 注意:读-改-写不是原子的,并发很高时计数会略少于实际值,做粗略限流足够。

export const meta: LumenMeta = {
  name: '分钟限流',
  permissions: ['kv'],
  config: {
    perMinute: { type: 'number', label: '每分钟最多请求数', default: 30 },
  },
}

const plugin: LumenPlugin = {
  auth(ctx) {
    const bucket = `rl:${ctx.key.id}:${Math.floor(Date.now() / 60000)}`
    const n = (kv.get(bucket) ?? 0) + 1
    kv.set(bucket, n, 120)
    if (n > ctx.config.perMinute) {
      return { reject: { status: 429, message: `请求太频繁:每分钟最多 ${ctx.config.perMinute} 次` } }
    }
  },
}

export default plugin
