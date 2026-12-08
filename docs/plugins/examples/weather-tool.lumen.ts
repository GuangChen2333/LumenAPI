/// <reference path="../lumen.d.ts" />

// 给模型加一个查天气的工具。客户端不需要知道这个工具:
// 模型调用它时由网关执行 tool 钩子,把结果交回模型,再继续生成回答。

export const meta: LumenMeta = {
  name: '天气工具',
  permissions: ['fetch'],
}

const plugin: LumenPlugin = {
  prompt() {
    return {
      tools: {
        add: [{
          name: 'get_weather',
          description: '查询一个城市当前的天气',
          parameters: {
            type: 'object',
            properties: { city: { type: 'string', description: '城市名,例如 Shanghai' } },
            required: ['city'],
          },
        }],
      },
    }
  },

  tool(ctx) {
    if (ctx.name !== 'get_weather') return { error: `未知工具 ${ctx.name}` }
    const res = fetch(`https://wttr.in/${encodeURIComponent(ctx.args.city)}?format=j1`)
    if (!res.ok) return { error: `查询失败,状态码 ${res.status}` }
    const now = res.json().current_condition[0]
    return {
      result: { city: ctx.args.city, temp_c: now.temp_C, description: now.weatherDesc[0].value, humidity: now.humidity },
    }
  },
}

export default plugin
