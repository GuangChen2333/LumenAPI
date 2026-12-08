/// <reference path="../lumen.d.ts" />

// 给发往上游的请求加请求头。作用范围里选了分组,就只对这些分组的上游生效
// (upstream_request 在选出分组之后运行,所以可以按分组限定)。
// 同时演示配置页的字段:section、map、boolean + showIf、list、keys、notice。

export const meta: LumenMeta = {
  name: '分组请求头',
  config: {
    base: { type: 'section', label: '固定请求头' },
    headers: { type: 'map', label: '附加请求头', keyLabel: '名称', valueLabel: '值', description: '每个发往上游的请求都会带上' },

    perModel: { type: 'boolean', label: '按模型设置额外的请求头' },
    rules: {
      type: 'list', label: '模型规则', addLabel: '添加规则', showIf: { field: 'perModel' },
      fields: {
        model: { type: 'string', label: '模型(支持 * 通配)', required: true },
        name: { type: 'string', label: '请求头名称', required: true },
        value: { type: 'string', label: '值' },
      },
    },

    scope: { type: 'section', label: '范围' },
    onlyKeys: { type: 'keys', label: '仅对这些密钥生效', description: '不选则对所有密钥生效' },
    scopeNote: { type: 'notice', description: '要限定分组,在插件的"作用范围"里选。' },
  },
}

type Config = {
  headers: Record<string, string>
  perModel: boolean
  rules: { model: string; name: string; value: string }[]
  onlyKeys: number[]
}

const plugin: LumenPlugin<Config> = {
  upstream_request(ctx) {
    const { headers, perModel, rules, onlyKeys } = ctx.config
    if (onlyKeys.length && !onlyKeys.includes(ctx.key.id)) return
    const out: Record<string, string> = { ...headers }
    if (perModel) {
      for (const r of rules) if (wildcard(r.model).test(ctx.model)) out[r.name] = r.value
    }
    if (Object.keys(out).length) return { headers: out }
  },
}

function wildcard(pattern: string): RegExp {
  const escaped = pattern.split('*').map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&'))
  return new RegExp('^' + escaped.join('.*') + '$')
}

export default plugin
