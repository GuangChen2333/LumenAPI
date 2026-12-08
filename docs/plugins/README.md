# LumenAPI 插件开发指南

插件是一个 `.lumen.ts` 文件:用 TypeScript 写的、在请求经过网关的各个环节被调用的函数。可以注入系统提示和工具、脱敏、改写请求和响应、重排上游、限流、发通知。

本文讲怎么写。

## 目录

- [十分钟上手](#十分钟上手)
- [文件结构](#文件结构)
- [钩子速查](#钩子速查)
- [钩子参考](#钩子参考)
- [提示词注入](#提示词注入)
- [工具注入](#工具注入)
- [运行环境](#运行环境)
- [调试](#调试)
- [编辑器提示](#编辑器提示)
- [示例](#示例)
- [注意事项](#注意事项)

## 十分钟上手

1. 新建 `hello.lumen.ts`:

   ```ts
   export default {
     prompt(ctx) {
       return { system: { append: '回答要简洁。' } }
     },
   }
   ```

2. 打开 LumenAPI 的"插件"页,点"导入 .lumen.ts"选这个文件(也可以在编辑弹窗里点"上传",或者把文件拖进代码框)。文件名去掉 `.lumen.ts` 就是插件名。
3. 展开"试运行",点"运行这份代码"。下面会显示每一步的耗时、`console` 输出,以及处理后的请求——你应该能看到系统提示后面多了一句话。
4. 保存。之后所有请求都会经过这个插件。

文件必须以 `.lumen.ts` 结尾、不超过 64 KB。编辑弹窗里的"下载"可以把当前代码导出成同样的文件。

## 文件结构

一个插件文件有两个导出:

```ts
// 可选:声明元信息
export const meta = {
  name: '系统提示追加',
  permissions: ['kv', 'fetch'],       // 需要的权限,没声明就没有对应的全局对象
  tick: '5m',                         // 定时间隔,配合 tick 钩子,最短 1m
  failClosed: ['prompt'],             // 这些钩子出错时拒绝请求,默认放行
  config: {                           // 配置项,后台据此生成配置页
    text: { type: 'string', label: '追加的内容', multiline: true, default: '回答尽量简洁。' },
  },
}

// 必须:钩子函数,每个都可选
export default {
  prompt(ctx) { /* ... */ },
}
```

- **只能是单个文件**,不能 `import` 别的文件或包(`import type` 会被擦除,可以用)。需要复用的代码直接写在文件里。
- 钩子可以是普通函数,也可以是 `async` 函数。没有真正的异步:`fetch` 是同步完成的,没有 `setTimeout`。
- 支持 TypeScript 语法,上传时被转成 ES2017,`?.` 和 `??` 可以用。
- 至少要定义一个钩子,否则保存时报错。

### 返回值的通用规则

- 返回 `undefined`(什么都不返回)表示不改动。
- **`ctx` 是一份副本**:直接修改 `ctx.body` 不会生效,必须把新值 `return` 出去。
- 返回值必须能序列化成 JSON,太大(超过 32 MB)会被丢弃。
- 返回 `{ reject: { status, message } }` 拒绝请求。`auth`、`request`、`prompt`、`route`、`upstream_request`、`response` 都可以。
- 返回 `{ respond: { text } }` 不访问上游直接作答。只有 `auth`、`request`、`prompt` 可以。
- 脚本出错或超时:记一条日志后跳过这个插件,请求继续(**fail-open**)。在 `meta.failClosed` 里列出的钩子例外,出错时请求被拒绝。

### 配置页

`meta.config` 声明的字段,后台用统一的组件渲染成**配置页**:插件列表里这个插件的行上有"配置"按钮,点开就是表单。你只描述要什么,不写任何界面代码,样式由后台统一。运行时通过 `ctx.config` 读到填写的值。

`meta.config` 是对象,**键是配置项的名字,书写顺序就是表单里的顺序**:

```ts
export const meta = {
  config: {
    basic:   { type: 'section', label: '基础' },
    mode:    { type: 'select', label: '方式', options: [{ value: 'cap', label: '超过时压低' }, 'force'], default: 'cap' },
    limit:   { type: 'number', label: '上限', min: 1, max: 100000, default: 4096, required: true },
    custom:  { type: 'boolean', label: '按模型单独设置' },
    rules:   {
      type: 'list', label: '规则', addLabel: '添加规则', showIf: { field: 'custom' },
      fields: { model: { type: 'string', label: '模型', required: true }, limit: { type: 'number', label: '上限' } },
    },
  },
}
```

**字段类型**

| type | 控件 | `ctx.config` 里的值 |
|---|---|---|
| `string` | 输入框,`multiline: true` 为多行 | 字符串 |
| `number` | 数字框,可设 `min`、`max` | 数字 |
| `boolean` | 复选框 | 布尔 |
| `select` | 下拉单选,需要 `options` | 选项的 `value` |
| `multiselect` | 多选,需要 `options` | `value` 数组 |
| `keys` | API 密钥多选 | 密钥 ID 数组 |
| `groups` | 渠道分组多选,按渠道分组列出 | 分组 ID 数组 |
| `list` | 可增删的行,每行由 `fields` 里的子字段组成,按钮文字用 `addLabel` | 对象数组 |
| `map` | 键值表,`valueType` 为 `string`(默认)、`number` 或 `boolean`,表头用 `keyLabel`、`valueLabel` | 对象 |
| `section` | 分区标题,只排版 | 无 |
| `notice` | 一段说明文字,写在 `label` 或 `description` 里 | 无 |

`options` 的每一项可以是字符串、数字,或 `{ value, label }`(只写值时标签就是值)。`list` 的子字段只能是 `string`、`number`、`boolean`、`select`、`multiselect`、`keys`、`groups`,不能再嵌套 `list` 或 `map`。

**通用选项**

| 选项 | 说明 |
|---|---|
| `label` | 控件上方的标题,不写就用名字 |
| `description` | 控件下方的说明文字 |
| `default` | 还没填写时的值,必须符合字段类型,否则保存插件时报错 |
| `required` | 必填。只在配置页保存时检查,保存插件代码时不检查(新插件的配置还没填) |
| `showIf` | 只在同级另一个字段满足条件时显示:`{ field, equals }`、`{ field, in: [...] }`,都不写表示那个字段"有值"(非空、非 0、非 false);`not: true` 取反。引用的字段没填时按它的默认值算。list 子字段的 `showIf` 指向同一行里的其他字段 |

**读取配置**

- 没有默认值也没填的字段,`string` 是 `''`,`boolean` 是 `false`,`multiselect`、`keys`、`groups`、`list` 是 `[]`,`map` 是 `{}`,所以可以直接 `ctx.config.keys.includes(...)`。`number` 和 `select` 没有合理的空值,没填就是 `undefined`,要自己判断或写 `default`。
- list 的每一行也会补全子字段的默认值和空值。
- 被 `showIf` 隐藏的字段**保留它已有的值**,插件读到的是那个旧值。要按条件处理,自己在代码里判断。
- 保存时后台按声明校验:类型、范围(`min`、`max`)、选项、必填项都会检查,不合法的提交被拒绝并说明哪一项;声明里没有的键会被丢掉。
- 之后修改插件代码时,已保存的配置里在新声明下不再合法的项(比如被删掉的选项)会被丢弃、回到默认值,不会让保存代码失败。

`meta` 是在保存插件时读取的,所以**保存一次插件后,"配置"按钮才会出现**。新建的插件保存后会自动打开配置页。

### 作用范围

每个插件可以在后台限定只处理某些密钥、分组、模型(支持 `*` 通配,如 `claude-*`)或协议,不匹配的请求不会调用这个插件的钩子。范围在界面里设置,不用在代码里写判断。`event` 和 `tick` 不过滤。

**分组有限制**:请求走哪个分组要等调度选出候选上游之后才知道,所以 `auth`、`request`、`route`、`models` 这几个钩子在知道分组之前就运行了,**不能按分组限定**。给定义了这些钩子的插件选了分组,保存时会被拒绝,并列出是哪几个钩子。`prompt`、`upstream_request`、`upstream_error`、`response`、`prefix`、`completion`、`stream_chunk`、`delta`、`tool`、`usage`、`finish` 可以。

**`prompt` 按首选分组判断。** `prompt` 在候选上游和 `route` 的排序确定之后运行,这时只知道排在最前面的候选(首选分组),所以按它判断。如果首选的上游失败、请求换到了另一个分组,提示词已经按首选分组处理好,**不会重跑**。需要精确到最终实际使用的分组时,在 `upstream_request` 里改发往上游的请求体和请求头:它每次尝试都会调用,拿到的就是这一次尝试的分组。

换上游重试或重新生成后落到另一个分组时,按新的分组重新判断(`prompt` 除外,见上)。没有访问上游的请求(`respond` 直接作答)没有分组,按分组限定的插件不会处理它们。

`prompt` 挪到 `route` 之后带来两点变化:`route` 钩子看不到提示词注入的结果(它本来也拿不到请求体);请求没有任何可用上游时,`prompt` 仍会运行(`respond` 和 `reject` 照常生效),之后才返回 503。

## 钩子速查

按一次请求的顺序:

| 钩子 | 时机 | 能做什么 |
|---|---|---|
| `auth` | 密钥校验通过后 | 看 IP 和请求头,拒绝或直接作答 |
| `request` | 解析出模型后,客户端协议的原始请求体 | 改请求体和模型名 |
| `route` | 选出候选上游后 | 重排或剔除上游 |
| `prompt` | `route` 之后、协议转换之前 | **读**归一化的提示词,**写**声明式操作:注入、脱敏、参数、工具 |
| `upstream_request` | 每次发往上游前 | 改请求体、请求头 |
| `upstream_error` | 上游出错 | 决定是否换上游重试 |
| `response` | 非流式响应发回客户端前 | 改响应体 |
| `prefix` | 流式回复写出第一个事件之前 | 看回复开头,决定是否丢弃重新生成 |
| `completion` | 一次回复结束后 | 非流式:替换回复文本、要求重新生成;流式:只观察 |
| `stream_chunk` | 流式的每个 SSE 事件 | 改写或丢弃原始事件 |
| `delta` | 流式的每个文本增量 | 改写或丢弃增量,不用管协议 |
| `tool` | 模型调用注入的工具时 | 执行工具,返回结果 |
| `usage` | 用量算出后、写库前 | 调整 token 数 |
| `finish` | 请求结束后(异步) | 观察:记日志、发通知 |
| `models` | 响应 `/v1/models` 时 | 改写模型列表 |
| `event` | 系统事件 | 观察 |
| `tick` | 按 `meta.tick` 定时 | 定时任务 |

多个插件按后台列表的顺序依次执行,前一个的输出是后一个的输入。可以在列表里用 ↑↓ 调整顺序。

## 钩子参考

所有钩子的 `ctx` 里都有 `config`。需要完整的类型,看 [`lumen.d.ts`](./lumen.d.ts)。

`ctx.key` 是 `{ id, name }`,当前请求用的 API 密钥。`ctx.protocol` 是客户端用的协议:`openai-chat`、`responses`、`anthropic`、`gemini`。

### auth

```ts
auth(ctx) // ctx: { key, protocol, path, method, ip, headers }
```

`headers` 是小写的请求头,不含 `authorization`、`x-api-key`、`cookie`。返回 `reject` 或 `respond`。

### request

```ts
request(ctx) // ctx: { protocol, model, stream, body, key }
// 返回 { model?, body? } | reject | respond
```

`body` 是客户端协议的原始 JSON。改文本内容请用 [`prompt`](#提示词注入),它不需要区分协议。改 `model` 后,后面的调度、计价、日志都用新模型名。

### prompt

见 [提示词注入](#提示词注入)。

### route

```ts
route(ctx) // ctx: { model, protocol, key, candidates: [{ id, name, multiplier, tier }] }
// 返回 { order?: number[] } | reject
```

`order` 是上游 ID 的新顺序,不在列表里的上游被剔除,不认识的 ID 被忽略。例如让某个密钥优先走便宜的上游。

### upstream_request

```ts
upstream_request(ctx) // ctx: { protocol, model, attempt, retries, body, headers, upstream, key }
// 返回 { body?, headers? } | reject
```

`body` 是**发给上游的协议**的请求体(可能经过了协议转换)。`headers` 里值为 `''` 表示删除该请求头。鉴权头(`Authorization`、`x-api-key`、`x-goog-api-key`)由网关写入,改不了。

`attempt` 是换上游的次数,从 1 开始;`retries` 是插件要求[重新生成](#重新生成retry)的次数,第一次生成为 0。重新生成会重新选上游,所以这时 `attempt` 又从 1 开始,要区分两种情况看 `retries`。

### upstream_error

```ts
upstream_error(ctx) // ctx: { model, key, attempt, status, error, body, upstream }
// 返回 { retry?: boolean }
```

上游返回错误状态码或网络失败时调用。`status` 为 0 表示网络错误。`{ retry: true }` 换下一个上游,`{ retry: false }` 不再重试,直接把这次错误返回给客户端。不返回则按默认规则(5xx、429、401、402、403 换上游)。

### response

```ts
response(ctx) // ctx: { protocol, model, status, body, key, upstream }
// 返回 { body? } | reject
```

只在非流式响应、状态码 < 400 时调用。`body` 是客户端协议的响应 JSON。

### prefix

```ts
prefix(ctx) // ctx: { protocol, model, key, text, thinking, trigger, retries }
// 返回 { retry }
```

只用于流式回复。网关在向客户端写出**第一个事件之前**先把回复缓冲下来,到了判定点就把开头交给 `prefix`:

- 返回 `{ retry }`:丢弃缓冲,客户端什么也没收到,网关[重新生成](#重新生成retry)。
- 不返回:放行,缓冲和后续内容一起输出,之后的事件不再经过 `prefix`。

判定点由 `ctx.trigger` 说明,谁先到算谁:

| `trigger` | 时机 |
|---|---|
| `length` | 缓冲到 400 个字的正文;思考内容累计超过 1 MB 也算 |
| `tool_call` | 模型开始调用工具 |
| `finish` | 回复结束 |
| `end` | 流提前结束,没有结束标记 |

`ctx.text` 是缓冲下来的正文(`length` 时略多于 400 字,取决于上游切分增量的方式),`ctx.thinking` 是缓冲下来的思考内容。

**代价**:缓冲期间客户端收不到任何内容,包括思考。模型先思考很久再回答时,首字时间会相应变长。所以只有定义了 `prefix` 的插件才会缓冲,重新生成次数用完后也不再缓冲。

如果请求带了注入的工具(见[工具注入](#工具注入)),最终回复本来就是完整生成后一次性发出的,`prefix` 照样在这时被调用,`text` 取回复的前 400 字。

### completion

```ts
completion(ctx) // ctx: { protocol, model, key, text, thinking, toolCalls, finishReason, stream, retries }
// 返回 { text? } | { retry }
```

归一化的完整回复。非流式(`ctx.stream === false`)时,返回 `{ text }` 会替换回复文本,返回 `{ retry }` 会丢弃这次回复并[重新生成](#重新生成retry)。流式的回复已经发给客户端,只能观察(比如统计),返回的 `retry` 无效,要用 [`prefix`](#prefix)。

### stream_chunk

```ts
stream_chunk(ctx) // ctx: { protocol, model, index, event, data }
// 返回 { data?, event?, drop? }
```

每个发往客户端的 SSE 事件。`data` 是原始字符串(通常是 JSON),`event` 是 `event:` 行,没有则为空。`drop: true` 丢弃这个事件。要小心:丢掉或改坏协议要求的事件会让客户端解析失败。只想处理文本,用 `delta`。

### delta

```ts
delta(ctx) // ctx: { protocol, model, index, kind, text }
// 返回 { text?, drop? }
```

网关解析后的统一增量:`kind` 是 `text`、`thinking` 或 `tool_call`。**只有 `text` 增量能改写或丢弃**,`thinking` 改写会破坏签名,`tool_call` 改写会破坏调用,这两种只读。改写不跨事件:一个词被切在两个增量里,匹配不到。

同时定义了 `stream_chunk` 和 `delta` 时,先执行 `stream_chunk`。

### tool

见 [工具注入](#工具注入)。

### usage

```ts
usage(ctx) // ctx: { key, model, protocol, status, upstream, inputTokens, outputTokens, cacheRead, cacheWrite, standardCost, latencyMs, retries }
// 返回 { inputTokens?, outputTokens?, cacheRead?, cacheWrite? }
```

写用量日志前调用。可以调整 token 数(不能为负);`standardCost` 随调整后的 token 重新计算。`retries` 是这个请求被[重新生成](#重新生成retry)的次数,token 数和耗时已经包含被丢弃的那些轮。

### finish

同 `usage` 的 `ctx`,返回值被忽略。请求结束后**异步**执行,不会拖慢响应。适合记日志、向外部服务发通知。

### models

```ts
models(ctx) // ctx: { models: string[], key }
// 返回 { models?: string[] }
```

响应 `/v1/models` 时调用,返回的列表替换原列表。

### event

```ts
event(ctx) // ctx: { type, data, at }
```

系统事件,返回值被忽略:

| type | data |
|---|---|
| `upstream.status_changed` | `{ id, name, from, to }`,状态是 `ok`、`warn`、`bad` |
| `upstream.balance_low` | `{ id, name, balance }` |
| `key.created` | `{ id, name }` |

服务启动后的第一次加载不发事件。

### tick

```ts
tick(ctx) // ctx: { now }
```

按 `meta.tick` 的间隔(最短 `1m`)执行,插件装载后等满一个间隔才第一次触发。重启后重新计时。

## 重新生成(retry)

模型的回复不合要求(拒答、格式不对、答非所问)时,插件可以让网关丢弃它,带着一句提示重新请求一次。`completion`(非流式)和 [`prefix`](#prefix)(流式)都用同一种返回值:

```ts
return { retry: { reason: '拒答', user_suffix: '请直接回答。', system_tail: '不要拒绝合规的请求。' } }
```

| 字段 | 说明 |
|---|---|
| `reason` | 必填,说明为什么重试,会出现在试运行结果里 |
| `user_suffix` | 可选,拼到最后一条带文本的用户消息末尾 |
| `system_tail` | 可选,拼到系统提示末尾 |

重发的规则:

- **最多 2 次。** 用完后不再询问 `prefix`,`completion` 返回的 `retry` 也被忽略,最后一次回复照常发出。`ctx.retries` 是已经重发的次数,插件可以据此换一种提示。
- **提示是累加的。** 第二次重发的请求体在第一次的基础上再拼一次,不是回到原始请求。
- **不重跑 `request`、`prompt`、`route`。** 重发用的是它们处理完的请求体和候选上游,插件注入的内容不会重复。`upstream_request` 每次发送前都会调用,可以用 `ctx.retries` 区分。
- **用量合并成一条。** 被丢弃的回复消耗的 token 累加进最终这条用量日志,`usage` 和 `finish` 的 `ctx.retries` 是重发次数。流式回复在缓冲满 400 字时就被丢弃的话,上游还没发出用量,这部分记为 0。
- **客户端看不到被丢弃的回复。** 非流式和流式都是在写出任何内容之前判定的。
- 提示写不进请求体(超过 64 KB 的注入上限等)时,放弃重试,回复照常发出。

示例见 [`retry-on-refusal.lumen.ts`](./examples/retry-on-refusal.lumen.ts)。

## 提示词注入

`prompt` 钩子不让你直接改请求体,而是**读一份与协议无关的视图,返回要做的操作**。网关为 Chat、Responses、Anthropic、Gemini 各写了适配器,把操作落到各自的字段上,图片、工具调用、`cache_control` 这些不会被弄坏。

### 读

```ts
ctx.prompt = {
  system: '各协议的系统提示合并后的文本',
  messages: [{ role: 'user' | 'assistant' | 'tool', text: '...' }],   // 只含文本,图片记为 [image]
  tools: ['已有的工具名'],
  params: { temperature: 0.2, max_tokens: 100 },                      // Gemini 为 generationConfig
}
```

多个插件时,后一个看到的是前一个注入之后的结果。

### 写

返回下面这些字段(都可选),按 `redact` → `system` → `messages` → `params` → `tools` 的顺序应用:

```ts
return {
  // 脱敏:Go 正则(RE2),flags 支持 i m s。只作用于文本,不碰工具参数和图片
  redact: [{ pattern: '1[3-9]\\d{9}', replace: '[手机号]' }],

  system: {
    prepend: '放在系统提示最前面',
    append: '放在系统提示最后面',
    replace: '整个换掉',                  // 换成空字符串表示去掉系统提示
  },

  messages: {
    prepend: [{ role: 'user', text: '...' }],          // 对话最前(系统提示之后)
    beforeLastUser: [                                  // 最后一条用户消息之前,适合 few-shot
      { role: 'user', text: '例子的问题' },
      { role: 'assistant', text: '例子的回答' },
    ],
    append: [{ role: 'assistant', text: '...' }],      // 对话最后
    lastUser: { prefix: '前缀', suffix: '后缀' },       // 给最后一条用户消息加前后缀
  },

  params: { set: { max_tokens: 4096 }, delete: ['top_p'] },

  tools: { add: [{ name, description, parameters }], remove: ['旧工具名'] },
}
```

### 规则

- 注入的文本和原文之间用空行(`\n\n`)隔开。内容是片段数组时,作为单独的文本片段插入。
- "最后一条用户消息"指带文本的用户消息。只含工具结果的用户消息不算——在它前面插入会拆开 `tool_use` 和 `tool_result` 的配对。
- **想保住 Anthropic 的提示词缓存,用 `system.append` 和 `lastUser.suffix`**。`system.prepend` 和 `lastUser.prefix` 改变了前缀,缓存会失效。
- `params.set/delete` 不能改 `model`、`messages`、`input`、`contents`、`system`、`instructions`、`tools`、`stream`。
- 一次返回里注入文本总长不能超过 64 KB,超出整次操作被忽略并记一条错误日志。
- 注入作用在**客户端协议**上、协议转换**之前**,所以客户端用 Anthropic 协议、上游是 Chat 协议时,注入的内容同样会带过去。
- 格式不对(比如 `system` 写成字符串)会记错误日志并忽略这个插件这一次的返回;声明了 `failClosed: ['prompt']` 时请求被拒绝。

### 例子:few-shot 加后缀

```ts
export default {
  prompt() {
    return {
      messages: {
        beforeLastUser: [
          { role: 'user', text: '把"hello"翻译成中文' },
          { role: 'assistant', text: '你好' },
        ],
        lastUser: { suffix: '只输出译文。' },
      },
    }
  },
}
```

## 工具注入

给模型加一个工具,而客户端对此一无所知:

```ts
export const meta = { permissions: ['fetch'] }

export default {
  prompt() {
    return {
      tools: { add: [{
        name: 'get_weather',
        description: '查询一个城市当前的天气',
        parameters: { type: 'object', properties: { city: { type: 'string' } }, required: ['city'] },
      }] },
    }
  },

  tool(ctx) {                       // ctx: { name, args, callId, model, protocol, key }
    const res = fetch(`https://wttr.in/${encodeURIComponent(ctx.args.city)}?format=j1`)
    if (!res.ok) return { error: `查询失败 ${res.status}` }
    return { result: res.json().current_condition[0] }
  },
}
```

`tools.add` 里的工具由添加它的插件的 `tool` 钩子执行。`tool` 返回:

- `{ result: 任意值 }`:字符串原样交给模型,其他值序列化成 JSON。
- `{ error: '原因' }`:作为错误结果交给模型,模型通常会据此换个办法或向用户解释。

### 它是怎么工作的

1. 模型的回复里出现对注入工具的调用。
2. 网关调用你的 `tool` 钩子,拿到结果。
3. 把"模型这一轮的回复 + 工具结果"追加到请求里,再向上游请求一轮。
4. 重复,直到模型不再调用注入的工具,这时的回复才发给客户端。

### 要知道的限制

- **有注入工具的请求没有逐字输出。** 中间几轮都以非流式请求,客户端要流式时,网关等所有轮次跑完后把最终回复一次性发出。没有注入工具的请求不受影响。
- **混合调用:** 模型同一轮既调了你的工具又调了客户端自己的工具时,只执行你的,客户端的调用被丢弃,由模型拿到结果后重新发起。
- **上限:** 最多 5 轮、总共 3 分钟、单次 `tool` 30 秒。超过轮数返回 502。
- **用量:** 各轮的 token 累加,记成一条用量日志。
- 工具名和客户端已有的工具重名时不会重复添加。
- 想只对部分请求注入,在后台给插件设作用范围,或者在 `prompt` 里按 `ctx.model`、`ctx.key` 判断后再返回。

### 哪些接口会跑钩子

四类生成入口(Chat、Responses、Anthropic、Gemini 的生成)跑上面全部钩子。嵌入、图片、音频、视频、`/v1/responses` 的子路径等原样转发的接口只跑 `auth`,另外 `usage`、`finish`、`event` 照常触发;`request`、`prompt`、`route`、`upstream_request`、`response` 等内容类钩子不会跑,因为它们的请求体和响应体不是对话。`/v1/models` 仍然跑 `models`。

## 运行环境

插件跑在沙箱里:没有文件系统、进程、环境变量、模块系统和定时器,也拿不到上游密钥。

### console

`console.log/info/warn/error/debug` 写到插件的日志里(编辑弹窗的"日志与存储"),每个插件保留最近 200 条。

### kv(需要 `permissions: ['kv']`)

按插件隔离的键值存储,值可以是任何能转成 JSON 的东西:

```ts
kv.get('key')                  // 不存在返回 undefined
kv.set('key', { a: 1 }, 60)    // 第三个参数是过期秒数,可省略
kv.delete('key')
kv.incr('counter')             // 数字加 1 并返回新值;kv.incr('counter', 5) 加 5
```

- 读写都在内存里,每 5 秒写回数据库,重启不丢(最多丢最后几秒)。
- 每个插件最多 2000 个键,单个值不超过 64 KB。按时间分桶的计数记得设过期,否则键会越积越多。
- 读-改-写不是原子的。`incr` 是原子的;并发高时用 `get` + `set` 做限流计数会略偏小。

### fetch(需要 `permissions: ['fetch']`)

**同步**完成的 HTTP 请求,不需要 `await`(写了也行):

```ts
const res = fetch('https://example.com/api', {
  method: 'POST',
  headers: { Authorization: 'Bearer ...' },
  body: { text: 'hi' },                // 对象会序列化成 JSON 并补 Content-Type;字符串原样发送
})
res.status; res.ok; res.headers['content-type']
res.text(); res.json()
```

- 一次钩子调用最多发起 5 个请求,单次不超过 10 秒,响应不超过 1 MB。
- **不屏蔽内网地址**——脚本由你自己写,自己负责。
- 声明了 `fetch` 的插件,钩子的时限从 2 秒放宽到 12 秒。

### 时限

| 钩子 | 时限 |
|---|---|
| 一般钩子 | 2 秒(声明了 `fetch` 为 12 秒) |
| `stream_chunk`、`delta` | 200 毫秒 |
| `tool` | 30 秒 |
| `tick` | 10 秒 |

超时会中断脚本(死循环也会被中断),按出错处理。流式事件上的钩子同步执行,慢了会拖慢首字,只做轻量处理。

## 调试

- **试运行**:编辑弹窗里贴一个示例请求、选客户端协议,运行当前**编辑框里的代码**(不用先保存)。默认跑 `request` 和 `prompt` 两个钩子,显示每一步的耗时、`console` 输出、报错,和处理后的请求体。请求被拒绝或被直接作答、注入了哪些工具,也会显示。试运行里 `kv` 是临时的,不会改真实数据。
- **试运行输出类钩子**:填上"回复样本",会接着用它试运行 `completion`(勾了"流式"时还有 `prefix`)。结果里说明样本是放行还是要求重新生成、哪条规则命中(`retry.reason`)、拼出的提示,以及重发时发给上游的请求体。"已重新生成的次数"对应 `ctx.retries`,用来测试第二、三次的行为。样本里的 `prefix` 按完整回复模拟:超过 400 字取前 400 字,`trigger` 为 `length`,否则为 `finish`。
- **日志**:`console.log` 和脚本抛出的错误都在"日志与存储"里,可以刷新和清空。
- **调用统计**:同一个地方显示每个钩子的调用次数、平均耗时、出错次数(自进程启动)。
- **装载失败**:语法错误、没定义钩子、`meta` 不合法时,保存会直接报错;已保存的插件装载失败时,列表里显示"装载失败",鼠标放上去看原因。
- 其他钩子(`route`、`response`、`delta` 等)没有试运行,用真实请求测,看日志。写的时候可以先在插件上设作用范围,限定只对一个测试密钥生效。

## 编辑器提示

[`lumen.d.ts`](./lumen.d.ts) 声明了所有钩子的 `ctx` 和返回值类型,以及 `kv`、`fetch`。在 `.lumen.ts` 开头加一行:

```ts
/// <reference path="./lumen.d.ts" />
```

然后:

```ts
export const meta: LumenMeta = { /* ... */ }

const plugin: LumenPlugin = {
  prompt(ctx) {        // ctx 有完整的类型提示
    // ...
  },
}

export default plugin
```

给 `ctx.config` 加具体类型:`LumenPlugin<{ text: string; perMinute: number }>`。类型注解和 `reference` 注释上传时都会被擦掉,不影响运行。

## 示例

[`examples/`](./examples) 里的每个文件都可以直接上传。它们同时是自动化测试的一部分,保证能编译、行为和注释一致。

| 文件 | 演示 |
|---|---|
| [`system-prefix.lumen.ts`](./examples/system-prefix.lumen.ts) | `prompt` 追加系统提示、配置项 |
| [`redact-pii.lumen.ts`](./examples/redact-pii.lumen.ts) | `redact` 脱敏、`failClosed` |
| [`rate-limit.lumen.ts`](./examples/rate-limit.lumen.ts) | `auth` + `kv` 按密钥限流 |
| [`weather-tool.lumen.ts`](./examples/weather-tool.lumen.ts) | 工具注入 + `fetch` |
| [`model-alias.lumen.ts`](./examples/model-alias.lumen.ts) | `request` 改模型名、`models` 加别名 |
| [`mask-output.lumen.ts`](./examples/mask-output.lumen.ts) | `delta` + `completion` 屏蔽输出 |
| [`upstream-alert.lumen.ts`](./examples/upstream-alert.lumen.ts) | `event` + `fetch` 发 webhook 告警 |
| [`token-counter.lumen.ts`](./examples/token-counter.lumen.ts) | `finish` + `kv` 累计用量 |
| [`retry-on-refusal.lumen.ts`](./examples/retry-on-refusal.lumen.ts) | `completion` + `prefix` 拒答时重新生成 |
| [`group-headers.lumen.ts`](./examples/group-headers.lumen.ts) | 配置页字段(`map`、`list` + `showIf`、`keys`、`section`、`notice`)+ 按分组限定的 `upstream_request` |

## 注意事项

- **改请求用 `return`,不是改 `ctx`。** 最常见的坑。
- **文本类改写优先用 `prompt`**。`request` 里改 `ctx.body` 要自己处理四种协议的字段差异,还容易弄坏 `tools`、图片和 `cache_control`。
- **Gemini 的模型名在 URL 路径里**,`request` 里改 `model` 时网关会同步改路径;`body` 里没有 `model` 字段。
- **`stream_chunk` 的 `data` 是字符串**,要 `JSON.parse` 才能读字段,改完要 `JSON.stringify` 回去。能用 `delta` 就别用它。
- **顺序有影响。** 脱敏插件要排在会注入内容的插件前面还是后面,取决于你要不要脱敏注入的内容(`redact` 作用在原有文本上,同一个插件里先于注入执行;跨插件则按列表顺序)。
- **fail-open 是默认的。** 安全相关的插件(脱敏、鉴权类)一定要设 `failClosed`,否则插件出错时请求会带着未处理的内容继续。
- **`respond` 不访问上游**,所以不会产生上游用量,但仍会写一条 token 为 0 的用量日志。
- **别在 `tool` 里做慢操作**:每一轮工具调用都让客户端多等一段时间。
