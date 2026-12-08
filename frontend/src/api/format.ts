// 把时间格式化成"N 分钟前"这类相对时间
export function ago(iso: string | null | undefined): string {
  if (!iso) return '从未'
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (s < 60) return '刚刚'
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`
  return `${Math.floor(s / 86400)} 天前`
}

export const day = (iso: string) => iso.slice(0, 10)
