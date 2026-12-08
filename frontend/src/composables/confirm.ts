import { reactive } from 'vue'

export interface ConfirmOptions {
  title: string
  message?: string
  confirmText?: string
  // 破坏性操作用红色按钮,并默认聚焦"取消"
  danger?: boolean
}

export const confirmState = reactive({ open: false, title: '', message: '', confirmText: '确定', danger: false })

let pending: ((ok: boolean) => void) | null = null

// 取代浏览器自带的 confirm():返回用户是否确认
export function confirmAction(opts: ConfirmOptions): Promise<boolean> {
  pending?.(false) // 上一个还没回答的直接视为取消
  Object.assign(confirmState, { open: true, title: opts.title, message: opts.message ?? '', confirmText: opts.confirmText ?? '确定', danger: opts.danger ?? false })
  return new Promise((resolve) => {
    pending = resolve
  })
}

export function answerConfirm(ok: boolean) {
  confirmState.open = false
  pending?.(ok)
  pending = null
}
