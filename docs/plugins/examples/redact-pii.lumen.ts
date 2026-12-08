/// <reference path="../lumen.d.ts" />

// 发给上游之前,把手机号、邮箱、身份证号换成占位符。
// failClosed:脱敏出错时拒绝请求,而不是把明文发出去。
// 规则按顺序执行:身份证号里有连续 11 位数字,必须排在手机号前面;\b 保证不会从更长的数字串里截一段。

export const meta: LumenMeta = {
  name: '敏感信息脱敏',
  failClosed: ['prompt'],
}

const plugin: LumenPlugin = {
  prompt() {
    return {
      redact: [
        { pattern: '\\b\\d{17}[\\dXx]\\b', replace: '[身份证号]' },
        { pattern: '\\b1[3-9]\\d{9}\\b', replace: '[手机号]' },
        { pattern: '[\\w.+-]+@[\\w-]+(\\.[\\w-]+)+', replace: '[邮箱]' },
      ],
    }
  },
}

export default plugin
