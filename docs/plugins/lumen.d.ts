// LumenAPI 插件的类型声明。写 .lumen.ts 时在文件开头加一行即可获得编辑器提示:
//
//   /// <reference path="./lumen.d.ts" />
//
// 这些声明都是全局的,不需要 import。上传到 LumenAPI 时类型会被直接擦除。

type LumenProtocol = 'openai-chat' | 'responses' | 'anthropic' | 'gemini'
type LumenHook =
  | 'auth' | 'request' | 'route' | 'prompt' | 'upstream_request' | 'upstream_error' | 'response'
  | 'prefix' | 'completion' | 'stream_chunk' | 'delta' | 'tool' | 'usage' | 'finish' | 'models' | 'event' | 'tick'

// ---- meta -------------------------------------------------------------------

/** 选项:字符串、数字,或 { value, label } */
type LumenOption = string | number | { value: string | number; label?: string }

/** 字段只在同级另一个字段满足条件时显示。equals 和 in 都不写表示那个字段"有值"(非空、非 0、非 false) */
type LumenShowIf = { field: string; not?: boolean; equals?: unknown; in?: unknown[] }

interface LumenFieldBase {
  label?: string
  /** 显示在控件下面的说明 */
  description?: string
  /** 必填。只在配置页保存时检查,被 showIf 隐藏的必填项不检查 */
  required?: boolean
  showIf?: LumenShowIf
}

/** list 每一行里能用的字段:不能再嵌套 list、map 或布局字段 */
type LumenScalarField = LumenFieldBase & (
  | { type: 'string'; multiline?: boolean; default?: string }
  | { type: 'number'; min?: number; max?: number; default?: number }
  | { type: 'boolean'; default?: boolean }
  | { type: 'select'; options: LumenOption[]; default?: string | number }
  | { type: 'multiselect'; options: LumenOption[]; default?: (string | number)[] }
  /** API 密钥,多选,值是密钥 ID 数组 */
  | { type: 'keys'; default?: number[] }
  /** 渠道分组,多选,值是分组 ID 数组 */
  | { type: 'groups'; default?: number[] }
)

/**
 * 配置页的一个字段。meta.config 是对象,键是配置项的名字,书写顺序就是表单里的顺序。
 * section 和 notice 只用来排版,不产生配置值。
 */
type LumenConfigField =
  | LumenScalarField
  | (LumenFieldBase & { type: 'list'; fields: Record<string, LumenScalarField>; addLabel?: string; default?: object[] })
  | (LumenFieldBase & { type: 'map'; valueType?: 'string' | 'number' | 'boolean'; keyLabel?: string; valueLabel?: string; default?: Record<string, unknown> })
  | { type: 'section'; label: string; description?: string; showIf?: LumenShowIf }
  | { type: 'notice'; label?: string; description?: string; showIf?: LumenShowIf }

interface LumenMeta {
  name?: string
  /** 没声明就没有对应的全局对象 */
  permissions?: ('kv' | 'fetch')[]
  /** 定时间隔,最短 "1m",配合 tick 钩子 */
  tick?: string
  /** 这些钩子出错或超时时拒绝请求;默认放行 */
  failClosed?: LumenHook[]
  /** 后台据此生成配置页(插件列表里的"配置"按钮),脚本里用 ctx.config 读取 */
  config?: Record<string, LumenConfigField>
}

// ---- 公共片段 ---------------------------------------------------------------

interface LumenKey { id: number; name: string }
interface LumenUpstream { id: number; name: string; multiplier: number }
interface LumenToolCall { id: string; name: string; args: any }
interface LumenMsg { role: 'user' | 'assistant'; text: string }

interface LumenReject { reject: { status?: number; message?: string } }
/** 不访问上游,直接作答。text 形式按客户端协议自动生成响应(含流式);body 形式原样返回 */
interface LumenRespond { respond: { text?: string; finish_reason?: string } | { status?: number; body: unknown } }

type LumenResult<T = never> = T | void | Promise<T | void>

// ---- 各钩子的 ctx 与返回值 ----------------------------------------------------

interface LumenBase<C> { config: C }
interface LumenRequestBase<C> extends LumenBase<C> { protocol: LumenProtocol; model: string; key: LumenKey }

interface LumenAuthCtx<C> extends LumenBase<C> {
  key: LumenKey; protocol: LumenProtocol; path: string; method: string; ip: string
  /** 小写的请求头,不含 Authorization、x-api-key、cookie */
  headers: Record<string, string>
}

interface LumenRequestCtx<C> extends LumenRequestBase<C> { stream: boolean; body: any }
interface LumenRequestOut { model?: string; body?: unknown }

interface LumenPromptView {
  /** 各协议的系统提示合并后的文本 */
  system: string
  /** 只含文本,图片记为 [image];tool 是工具结果 */
  messages: { role: 'user' | 'assistant' | 'tool'; text: string }[]
  tools: string[]
  /** 顶层参数;Gemini 为 generationConfig */
  params: Record<string, unknown>
}
interface LumenPromptCtx<C> extends LumenRequestBase<C> { stream: boolean; prompt: LumenPromptView | null }
interface LumenPromptOut {
  /** 先于其他操作应用。pattern 是 Go 正则,flags 支持 i m s */
  redact?: { pattern: string; flags?: string; replace: string }[]
  system?: { prepend?: string; append?: string; replace?: string }
  messages?: {
    prepend?: LumenMsg[]
    beforeLastUser?: LumenMsg[]
    append?: LumenMsg[]
    lastUser?: { prefix?: string; suffix?: string }
  }
  params?: { set?: Record<string, unknown>; delete?: string[] }
  /** add 的工具由当前插件的 tool 钩子执行 */
  tools?: { add?: { name: string; description?: string; parameters?: unknown }[]; remove?: string[] }
}

interface LumenRouteCtx<C> extends LumenBase<C> {
  model: string; protocol: LumenProtocol; key: LumenKey
  candidates: { id: number; name: string; multiplier: number; tier: number }[]
}
interface LumenRouteOut { order?: number[] }

interface LumenUpstreamRequestCtx<C> extends LumenRequestBase<C> {
  /** 换上游的次数,从 1 开始;重新生成时重新从 1 数 */
  attempt: number
  /** 插件要求重新生成(retry)的次数,第一次生成为 0 */
  retries: number
  body: any; headers: Record<string, string>; upstream: LumenUpstream
}
interface LumenUpstreamRequestOut { body?: unknown; headers?: Record<string, string> }

interface LumenUpstreamErrorCtx<C> extends LumenBase<C> {
  model: string; key: LumenKey; attempt: number
  /** 0 表示网络错误 */
  status: number; error: string; body: string; upstream: { id: number; name: string }
}
interface LumenUpstreamErrorOut { retry?: boolean }

interface LumenResponseCtx<C> extends LumenRequestBase<C> { status: number; body: any; upstream: LumenUpstream }
interface LumenResponseOut { body?: unknown }

/**
 * 丢弃这次回复,拼上提示后向上游重发。用 completion(非流式)或 prefix(流式)返回。
 * user_suffix 拼到最后一条用户消息末尾,system_tail 拼到系统提示末尾。最多重发 2 次。
 */
interface LumenRetry { retry: { reason: string; user_suffix?: string; system_tail?: string } }

interface LumenPrefixCtx<C> extends LumenRequestBase<C> {
  /** 缓冲下来的回复开头 */
  text: string
  /** 开头缓冲到的思考内容 */
  thinking: string
  /** 判定点的原因:缓冲满 400 字、模型要调用工具、回复结束、流提前结束 */
  trigger: 'length' | 'tool_call' | 'finish' | 'end'
  /** 已经重新生成的次数 */
  retries: number
}

interface LumenCompletionCtx<C> extends LumenRequestBase<C> {
  text: string; thinking: string; toolCalls: LumenToolCall[]; finishReason: string
  /** true 表示流式回复,已经发出,只能观察,retry 无效 */
  stream: boolean
  /** 已经重新生成的次数 */
  retries: number
}
interface LumenCompletionOut { text?: string }

interface LumenStreamChunkCtx<C> extends LumenBase<C> {
  protocol: LumenProtocol; model: string; index: number
  /** SSE 的 event: 行,没有则为空字符串 */
  event: string
  /** SSE 的 data: 内容(通常是 JSON 字符串) */
  data: string
}
interface LumenStreamChunkOut { data?: string; event?: string; drop?: boolean }

interface LumenDeltaCtx<C> extends LumenBase<C> {
  protocol: LumenProtocol; model: string; index: number
  kind: 'text' | 'thinking' | 'tool_call'; text: string
}
/** 只有 text 增量能改写或丢弃 */
interface LumenDeltaOut { text?: string; drop?: boolean }

interface LumenToolCtx<C> extends LumenBase<C> {
  name: string; args: any; callId: string; model: string; protocol: LumenProtocol; key: LumenKey
}
type LumenToolOut = { result: unknown } | { error: string }

interface LumenUsageCtx<C> extends LumenBase<C> {
  key: LumenKey; model: string; protocol: LumenProtocol; status: number; upstream: LumenUpstream
  inputTokens: number; outputTokens: number; cacheRead: number; cacheWrite: number
  standardCost: number; latencyMs: number
  /** 插件要求重新生成的次数;token 数已经包含被丢弃的那些轮 */
  retries: number
}
interface LumenUsageOut { inputTokens?: number; outputTokens?: number; cacheRead?: number; cacheWrite?: number }

interface LumenModelsCtx<C> extends LumenBase<C> { models: string[]; key: LumenKey }
interface LumenModelsOut { models?: string[] }

type LumenEvent =
  | { type: 'upstream.status_changed'; data: { id: number; name: string; from: 'ok' | 'warn' | 'bad'; to: 'ok' | 'warn' | 'bad' } }
  | { type: 'upstream.balance_low'; data: { id: number; name: string; balance: number } }
  | { type: 'key.created'; data: { id: number; name: string } }
type LumenEventCtx<C> = LumenBase<C> & LumenEvent & { at: string }

interface LumenTickCtx<C> extends LumenBase<C> { now: string }

// ---- 插件对象 ---------------------------------------------------------------

/** export default 的对象。每个钩子都可选,没有定义的钩子零开销。C 是 meta.config 对应的类型 */
interface LumenPlugin<C = Record<string, any>> {
  auth?(ctx: LumenAuthCtx<C>): LumenResult<LumenReject | LumenRespond>
  request?(ctx: LumenRequestCtx<C>): LumenResult<LumenRequestOut | LumenReject | LumenRespond>
  prompt?(ctx: LumenPromptCtx<C>): LumenResult<LumenPromptOut | LumenReject | LumenRespond>
  route?(ctx: LumenRouteCtx<C>): LumenResult<LumenRouteOut | LumenReject>
  upstream_request?(ctx: LumenUpstreamRequestCtx<C>): LumenResult<LumenUpstreamRequestOut | LumenReject>
  upstream_error?(ctx: LumenUpstreamErrorCtx<C>): LumenResult<LumenUpstreamErrorOut>
  response?(ctx: LumenResponseCtx<C>): LumenResult<LumenResponseOut | LumenReject>
  prefix?(ctx: LumenPrefixCtx<C>): LumenResult<LumenRetry>
  completion?(ctx: LumenCompletionCtx<C>): LumenResult<LumenCompletionOut | LumenRetry>
  stream_chunk?(ctx: LumenStreamChunkCtx<C>): LumenResult<LumenStreamChunkOut>
  delta?(ctx: LumenDeltaCtx<C>): LumenResult<LumenDeltaOut>
  tool?(ctx: LumenToolCtx<C>): LumenResult<LumenToolOut>
  usage?(ctx: LumenUsageCtx<C>): LumenResult<LumenUsageOut>
  finish?(ctx: LumenUsageCtx<C>): LumenResult
  models?(ctx: LumenModelsCtx<C>): LumenResult<LumenModelsOut>
  event?(ctx: LumenEventCtx<C>): LumenResult
  tick?(ctx: LumenTickCtx<C>): LumenResult
}

// ---- 全局对象 ---------------------------------------------------------------

/** 需要 meta.permissions 里有 'kv'。按插件隔离,每 5 秒写回数据库,最多 2000 个键,单值 ≤ 64 KB */
declare const kv: {
  get(key: string): any
  /** ttlSeconds 到期后自动消失 */
  set(key: string, value: unknown, ttlSeconds?: number): void
  delete(key: string): void
  /** 数字加 by(默认 1)并返回新值,键不存在时从 0 开始。保留原有的过期时间 */
  incr(key: string, by?: number): number
}

interface LumenFetchResponse {
  status: number
  ok: boolean
  /** 响应头名都是小写 */
  headers: Record<string, string>
  text(): string
  json(): any
}

/** 需要 meta.permissions 里有 'fetch'。同步完成(不需要 await),一次钩子调用最多发起 5 个请求,单次不超过 10 秒,响应不超过 1 MB */
declare function fetch(url: string, init?: {
  method?: string
  headers?: Record<string, string>
  /** 对象会被序列化为 JSON 并补上 Content-Type */
  body?: string | object
}): LumenFetchResponse

declare const console: { log(...a: unknown[]): void; info(...a: unknown[]): void; warn(...a: unknown[]): void; error(...a: unknown[]): void; debug(...a: unknown[]): void }
