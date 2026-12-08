# LumenAPI

把你手上零散的 API 中转站接到一起,只留一个地址。客户端只认 LumenAPI,背后用哪个站、哪个分组、什么倍率,由它按你排的优先级去挑,某个站挂了自动换下一个。

它是给个人用的:一个登录账号,不注册、不扣费。每次请求按官方价估算花了多少,只用来看账。支持 sub2api、new-api 和自定义站点。

![用量总览](docs/screenshots/overview.jpg)

## 它能做什么

**一个地址接所有站点**
OpenAI Chat、Responses、Anthropic Messages、Gemini 四种协议都能进,模型是哪家的就转成哪家的协议。Claude Code、Codex、各种 SDK 都不用改,Base URL 填 `http://你的地址/v1`(Anthropic 客户端不带 `/v1`)。

**渠道和分组**
一个站点是一个渠道,站点里不同倍率、不同密钥的线路是它的分组。余额按渠道看一份,倍率按分组各自记。

![渠道](docs/screenshots/upstreams.jpg)

**倍率自动读取**
sub2api 直接读站点声明的倍率和高峰时段;new-api 从这把密钥的消费日志里取实际计费用的倍率。读不到时会自己发一条 1 token 的请求去触发。

**优先级和自动切换**
按档排序,同一档里按权重分流,失败的上游短暂冷却后自动回来。还能建分时方案,白天和夜里用不同的排法。

**每把密钥可以有自己的路线**
给编程助手配一条专线,给脚本配另一条。选了就严格按你给的顺序走,不选就跟全局。

**看得见的成本**
用量页按天画出花费,每条请求带 token、缓存读写、首字时间、速度和上游倍率。单价默认取 models.dev 的官方价,也可以手改。

**盯着站点状态**
每个分组有可用率条、首字时间和速度。余额偏低会提示,耗尽的渠道自动不再调度。

**插件**
用 TypeScript 写脚本,可以在请求的各个环节动手:改提示词、脱敏、加工具、重排上游、改响应、做通知和定时任务。也可以直接导入别人写的 `.lumen.ts`。

**还有这些**
- 同一个模型在不同站点名字不一样,给分组加别名,客户端用同一个名字。
- 同一段对话尽量回到同一个上游,提示词缓存才能命中。
- 嵌入、图片、语音、视频、`count_tokens` 等接口也能转发。

各项的详细规则见[使用说明](docs/usage.md)。

## 快速开始

### Docker

```sh
cp .env.example .env   # 改掉里面的密码、密钥和管理员账号
docker compose up -d --build
```

打开 `http://localhost:8080`,用 `.env` 里的管理员账号登录。

### 本地运行

需要 Go、Node 和一个 PostgreSQL。

```sh
make build             # 构建前端并嵌入后端,生成 bin/lumen
LUMEN_DATABASE_URL='postgres://user:pass@localhost:5432/lumen?sslmode=disable' \
LUMEN_ADMIN_EMAIL=admin@example.com LUMEN_ADMIN_PASSWORD=change-me \
LUMEN_ADDR=:8080 ./bin/lumen
```

开发前端时:`cd backend && go run ./cmd/lumen`,另开终端 `cd frontend && npm ci && npm run dev`,`/api` 和 `/v1` 会代理到 8080。

### 第一次用

1. 在「上游」添加渠道:填地址、密钥,点「获取模型列表」,勾选要用的模型。
2. 在「优先级」排好顺序。
3. 在「API 密钥」给每个客户端建一把密钥。
4. 客户端填 LumenAPI 的地址和这把密钥。

## 配置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `LUMEN_ADDR` | `:8080` | 监听地址 |
| `LUMEN_DATABASE_URL` | 本地开发库 | PostgreSQL 连接串 |
| `LUMEN_JWT_SECRET` | `dev-only-change-me` | 登录令牌签名密钥,正式使用必须修改 |
| `LUMEN_ADMIN_EMAIL` / `LUMEN_ADMIN_PASSWORD` | 空 | 还没有账号时,用它创建第一个账号 |
| `LUMEN_TZ` | `Asia/Shanghai` | 时段费率和每日统计的时区 |
| `LUMEN_PROBE_INTERVAL` | `1m` | 主动探测间隔。每次会向上游真实发一条极短的对话,可按分组单独关闭 |

## 文档

- [使用说明](docs/usage.md):渠道与分组、倍率、接口、监测、统计、协议转换、额度脚本
- [插件开发指南](docs/plugins/README.md)

协议转换基于 sub2api 的 `pkg/apicompat`。
