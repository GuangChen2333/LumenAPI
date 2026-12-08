export class ApiError extends Error {
  constructor(message: string, readonly status: number) {
    super(message)
  }
}

interface Options {
  method?: string
  body?: unknown
}

function token(): string {
  try {
    return JSON.parse(localStorage.getItem('lumen.session') ?? '{}').token ?? ''
  } catch {
    return ''
  }
}

// 统一的请求封装:带登录令牌,失败时抛出带后端提示的 ApiError。
export async function request<T>(path: string, opts: Options = {}): Promise<T> {
  const t = token()
  const res = await fetch(path, {
    method: opts.method ?? 'GET',
    headers: { ...(opts.body ? { 'Content-Type': 'application/json' } : {}), ...(t ? { Authorization: `Bearer ${t}` } : {}) },
    body: opts.body ? JSON.stringify(opts.body) : undefined,
  })
  if (res.status === 401 && t) {
    localStorage.removeItem('lumen.session')
    location.assign('/login')
  }
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new ApiError(data.error ?? '请求失败', res.status)
  return data as T
}

export const money = (n: number) => '$' + n.toFixed(2)

// 小于一分钱的金额多显示几位,避免把真实的小额消耗显示成 $0.00
export const moneyFine = (n: number) => (n > 0 && n < 0.01 ? '$' + n.toFixed(4) : money(n))
