import type { ConfigField } from '../api/types'

export type Values = Record<string, unknown>

const isLayout = (f: ConfigField) => f.type === 'section' || f.type === 'notice'

/** 有没有需要填写的配置项(布局类的 section、notice 不算)。 */
export const hasValueFields = (fields: ConfigField[]) => fields.some((f) => !isLayout(f))

const clone = <T>(v: T): T => (v === undefined ? v : JSON.parse(JSON.stringify(v)))

function empty(v: unknown): boolean {
  if (v === undefined || v === null) return true
  if (typeof v === 'string') return v.trim() === ''
  if (Array.isArray(v)) return v.length === 0
  if (typeof v === 'object') return Object.keys(v as object).length === 0
  return false
}

/** 按 showIf 判断字段当前是否显示,规则与后端一致:引用的字段没填时按它的默认值算。 */
export function visible(fields: ConfigField[], f: ConfigField, values: Values): boolean {
  const c = f.showIf
  if (!c) return true
  const ref = fields.find((x) => x.name === c.field)
  if (!ref) return true
  const v = c.field in values ? values[c.field] : ref.default
  const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)
  let hit: boolean
  if (c.equals !== undefined && c.equals !== null) hit = same(v, c.equals)
  else if (c.in?.length) hit = c.in.some((x) => same(v, x))
  else hit = !empty(v) && v !== false && v !== 0
  return hit !== !!c.not
}

/** 新增一行 list 时的初始值:子字段的默认值,没有默认值的按类型给空值。 */
export function newRow(fields: ConfigField[]): Values {
  return fillDefaults(fields, {})
}

/** 用声明的默认值补全已保存的配置,生成表单要编辑的值(深拷贝,不改动原对象)。 */
export function fillDefaults(fields: ConfigField[], saved: Values): Values {
  const out: Values = {}
  for (const f of fields) {
    if (isLayout(f)) continue
    if (f.name in saved && saved[f.name] !== undefined && saved[f.name] !== null) out[f.name] = clone(saved[f.name])
    else if (f.default !== undefined && f.default !== null) out[f.name] = clone(f.default)
    else out[f.name] = blank(f)
    if (f.type === 'list') out[f.name] = ((out[f.name] as Values[]) ?? []).map((row) => fillDefaults(f.fields ?? [], row))
  }
  return out
}

function blank(f: ConfigField): unknown {
  switch (f.type) {
    case 'string': return ''
    case 'boolean': return false
    case 'multiselect': case 'keys': case 'groups': case 'list': return []
    case 'map': return {}
    case 'select': return ''
    default: return undefined // number:留空
  }
}

/** 提交前去掉没填的数字和没选的下拉:它们的空值不是合法的值,留着服务端会拒绝。 */
export function prune(fields: ConfigField[], values: Values): Values {
  const out: Values = {}
  for (const f of fields) {
    if (isLayout(f)) continue
    const v = values[f.name]
    if (v === undefined || v === null) continue
    if ((f.type === 'number' || f.type === 'select') && v === '') continue
    out[f.name] = f.type === 'list' ? (v as Values[]).map((row) => prune(f.fields ?? [], row)) : v
  }
  return out
}
