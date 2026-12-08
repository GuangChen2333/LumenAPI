# 使用说明

各功能的细节和规则。上手流程和配置见[README](../README.md)。

## 渠道与分组

一个站点是一个渠道,渠道下有一个或多个分组,每个分组有自己的密钥、倍率、模型、探测和优先级位置。新建渠道时同时建第一个分组;要在同一站点用另一把密钥(比如不同倍率的分组),在渠道卡片上点"添加分组"。余额属于渠道,用"余额分组"的密钥查询,只查一次。余额耗尽时,渠道下的分组一起停止调度。删除余额分组时,余额分组改为渠道里编号最小的其余分组;渠道的最后一个分组不能单独删除,要移除请删除渠道。名称显示为"渠道 · 分组"。

## new-api 的账号余额

new-api 的令牌可以设成"无限额度",这时令牌自己的额度接口(`/api/usage/token`)返回"不限额",但它花的其实是账号的余额,界面会显示成"不限额",余额偏低和耗尽保护也不会生效。

渠道(类型为 new-api)里可以单独填**账号令牌**和**用户 ID**:
- 填了账号令牌后,余额用 `GET /api/user/self` 查账号余额(`quota` 除以"每美元额度"),卡片上显示"账号余额"。这时不再用分组的密钥查余额。
- 没填就保持原来的方式,用分组的密钥查它自己的额度。
- 账号令牌是 new-api 个人设置里生成的访问令牌;用户 ID 是账号的数字 ID,旧版 new-api 要求随请求带上,新版不需要,可以留空。新版 new-api 的访问令牌有作用域,需要允许读取账号信息。
- 令牌只保存在服务端,接口不会返回它,界面只显示"是否已设置";编辑时留空表示不修改,点"清除"才会删除。
- 账号令牌属于渠道,同一站点的所有分组共用。

## 模型别名

分组里可以给上游的模型起别名:客户端用别名请求,转发时换成上游的真实名称。同一个模型在不同站点叫法不同时(例如 `claude-opus-4-5` 与 `claude-opus-4.5`),给其中一个分组加别名,客户端就能用同一个名称。别名在 `/v1/models` 里和真实模型一起列出。别名应当指向同一家族的模型,协议转换由客户端请求的名称决定。

## 会话粘性

同一档里有多个上游时,同一段对话会尽量回到上次的上游,让提示词缓存继续命中。依据是客户端的会话请求头,没有时取对话开头(系统提示加第一条用户消息)。粘性只在同一档内起作用,不会越过档位;密钥自选了上游顺序时不使用。Responses 的 `previous_response_id` 和视频任务这类对象只存在于创建它的上游,请求会回到那里。这些记录只在内存里保存 30 分钟。

## 接口

客户端的 Base URL 填 `http://localhost:8080/v1`;Anthropic 客户端(如 Claude Code)填 `http://localhost:8080`。

| 接口 | 说明 |
| --- | --- |
| `POST /v1/chat/completions`、`/v1/responses`、`/v1/messages`、`/v1beta/models/{model}:generateContent` | 四类生成入口,同协议透传,跨协议自动转换,含流式 |
| `POST /v1/messages/count_tokens`、Gemini `:countTokens` | Claude 模型问上游,上游没有时返回本地估算 |
| `GET /v1/models`、`/v1/models/{model}`、`/v1beta/models`、`/v1beta/models/{model}` | 这把密钥能用的模型,含别名 |
| `POST /v1/embeddings`、Gemini `:embedContent`、`:batchEmbedContents` | 嵌入 |
| `POST /v1/images/generations`、`/edits`、`/variations` | 图片 |
| `POST /v1/audio/speech`、`/transcriptions`、`/translations` | 语音合成与转写 |
| `/v1/videos`、`/v1/videos/{id}`、`/v1/videos/{id}/content` | 视频任务 |
| `/v1/responses/{id}`、`/v1/responses/compact`、`/v1/responses/input_tokens` | Responses 的读取、删除和子路径 |
| `POST /v1/completions`、`/v1/moderations`、`/v1/rerank` | 其余常见接口,原样转发 |

嵌入、图片、音频、视频和 Responses 子路径不做协议转换,请求原样发给上游,只负责选上游、故障转移和记用量;这些接口只经过插件的 `auth` 钩子。没有实现 Files、Batches、Realtime。

## 密钥的上游

新建密钥时可以从上游列表里挑选并排序:这个密钥只用选中的上游,严格按顺序依次尝试,前一个失败就换下一个。不选则使用全局优先级(含分时方案)。密钥自选的顺序不受档位、权重和分时方案影响。选择时能看到上游名称、倍率、状态、首字和 TPS。被停用或异常的上游照常跳过;所选上游都不可用时直接报错,不会回退到全局。上游被删除时会自动从密钥的列表里移除。

## 上游监测

- **主动探测**(默认开启):每分钟向上游真实发一条极短的对话(`Reply with only "ok".`,流式),量出可用性、首字时间(TTFT)和总耗时。探测模型默认自动挑名字像小模型的(haiku、mini、flash 等),也可以在上游里指定。
- **被动探测**:关闭主动探测后,只依据真实请求更新可用率、首字时间和生成速度,不产生额外调用。被动模式下连续失败 3 次会标为异常,但仍会被调度,请求成功后自动恢复。
- **TPS** 只来自流式响应且输出不少于 8 个 token 的请求;探测的回复只有一两个 token,量不出有意义的速度,所以主动探测不贡献 TPS。
- 首字时间指第一个文本增量出现的时刻,不含只带角色、不带内容的开头事件。

## 消耗统计

不扣费,只估算:模型单价乘以 token 数,缓存读写按各自单价。单价默认取 models.dev 的官方价,也可以手动改,没有定价的模型不统计。

models.dev 里同一个模型会出现在很多服务商,价格各不相同,取价规则是:
- 优先取模型原厂的价格:Anthropic、OpenAI、Google、xAI、DeepSeek、Mistral、Meta、Cohere、智谱(`zai`、`zhipuai`)、MiniMax、小米、月之暗面、阿里云。同一家的国际站(美元定价)排在国内站前面。
- 原厂没有这个模型时,才用转售商的价格,按服务商名字排序取第一个,保证每次同步结果一致。
- 模型名的各种写法(去掉 `厂商/` 前缀、日期后缀,`.` 与 `-` 互换)都先在原厂里找,找不到才退到转售商。
- 输入价或输出价缺失、或都是 0 的条目(各家的包月套餐)不采用。
- 手动定过价的模型不会被同步覆盖。阿里云同时托管别家的模型(例如 DeepSeek),这类模型在原厂没有条目时会取阿里云的标价。
上游的倍率(不分时倍率或时段倍率)只记录并展示。

倍率有三种方式:不分时(手动填一个倍率)、手动(自己填时段)、自动。sub2api 和 new-api 的分组新建时默认用自动:
- **sub2api**:读取 `/v1/sub2api/billing`,得到这把密钥所在分组的倍率,以及可选的高峰时段倍率,按上游声明的时区判断。
- **new-api**:new-api 没有按密钥查分组倍率的接口,所以读取这把密钥的消费日志(`/api/log/token`),取最近一条消费记录里的分组倍率;该用户在这个分组有专属倍率时用专属倍率。倍率是那次请求时的值,站点调整后要等下一次请求才会更新。主动探测和真实请求都会产生消费记录;读不到任何记录时,会自动发一条输出上限 1 个 token 的请求来产生一条,再读取。模型先用探测模型,再依次是名字像小模型的、其余的对话模型(嵌入、图片、语音这类不会用);某个模型失败(例如站点上它没有可用渠道)就自动换下一个,最多试 4 个。密钥无效或连不上这类换模型也没用的错误会立即停止。这条请求只在没有记录时发,同一个分组后台一小时内最多发一次;站点关了消费日志时读不到,会提示原因。
- 自定义上游没有倍率来源,只能手动填写。

自动获取每 10 分钟刷新一次,也可以在上游里手动刷新。

## 插件

"插件"页里用 TypeScript 写脚本,在请求的各个环节改写数据或做决定:鉴权、改写请求和模型、注入系统提示和工具、重排上游、自定义重试、改写响应和流、调整用量、改写模型列表,以及系统事件和定时任务。

```ts
export const meta = {
  config: { rule: { type: 'string', label: '追加到系统提示的内容', multiline: true, default: '回答要简洁。' } },
}
export default {
  prompt(ctx) {
    return { system: { append: ctx.config.rule } }
  },
}
```

编辑弹窗里的"试运行"可以用一个示例请求跑一遍 `request` 与 `prompt` 钩子,填上回复样本还能试运行 `prefix` 与 `completion`(含重新生成),都不访问上游。插件是 `.lumen.ts` 文件,可以在页面上传或导入。插件在 `meta.config` 里声明配置项,后台用统一的组件渲染成配置页,插件列表里点"配置"即可填写;作用范围可以限定到密钥、分组、模型或协议。写法、每个钩子的参数和返回值、提示词与工具注入的规则见[开发指南](plugins/README.md)。

## 自定义额度脚本

既不是 sub2api 也不是 new-api 的上游,选类型"自定义",在编辑框里用 TypeScript 写一个函数返回剩余额度(美元):

```ts
export default async function ({ baseUrl, apiKey }: { baseUrl: string; apiKey: string }) {
  const res = await fetch(`${baseUrl}/api/usage`, { headers: { Authorization: `Bearer ${apiKey}` } })
  const data = await res.json()
  return { remaining: Number(data.balance) }   // 不限额时返回 { unlimited: true }
}
```

脚本由后端用 esbuild 转成 JavaScript,在沙箱里运行:只有 `fetch`(同步完成,支持 `await`)和 `console.log`,
没有文件、进程、模块和定时器;单次最多 5 个请求,响应不超过 1 MB,整体限时 15 秒。
保存前可以点"试运行"查看返回值和日志。脚本由管理员编写,`fetch` 不限制目标地址,请只给可信的管理员账号。

## 协议转换

客户端协议与模型的原生协议一致时原样透传,不一致时转换:

| 模型 | 上游使用 | 其他协议的客户端 |
|---|---|---|
| `claude-*` | Anthropic Messages | Chat / Responses / Gemini 经转换 |
| `gemini-*` | Gemini 客户端透传,其余走 Chat Completions | Anthropic / Responses 经转换 |
| 其他(GPT 等) | Chat 与 Responses 客户端透传,其余走 Chat Completions | Anthropic / Gemini 经转换 |

协议转换基于 sub2api 的 `pkg/apicompat`(`backend/internal/protocol/apicompat`),Gemini 与 Chat 的互转为自写。
