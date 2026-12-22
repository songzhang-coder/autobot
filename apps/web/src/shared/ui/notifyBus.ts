/**
 * 全站通知总线：供非 React Controller 与 ToastProvider 共用。
 * 支持 info / success / warn / error 四级，队列有容量与 TTL。
 */

export type NotifyLevel = 'info' | 'success' | 'warn' | 'error'

export type NotifyItem = {
  id: string
  message: string
  level: NotifyLevel
  /** 可选点击动作（如跳任务历史并定位）；不改变既有通知的自动消失。 */
  onClick?: () => void
}

type Listener = (items: NotifyItem[]) => void

const NOTIFY_TTL_MS = 3200
const NOTIFY_MAX = 8

let revision = 0
let items: NotifyItem[] = []
const listeners = new Set<Listener>()

/** 向所有订阅方广播当前不可变队列快照。 */
function emit(): void {
  const snap = items.map((item) => ({ ...item }))
  for (const listener of listeners) listener(snap)
}

/** 将业务消息入队，并在 TTL 后自动移除。 */
function push(message: string, level: NotifyLevel = 'info', opts?: { onClick?: () => void }): void {
  const text = message.trim()
  if (!text) return
  const id = `n${++revision}`
  items = [...items, { id, message: text, level, ...(opts?.onClick ? { onClick: opts.onClick } : {}) }]
  if (items.length > NOTIFY_MAX) {
    items = items.slice(items.length - NOTIFY_MAX)
  }
  emit()
  window.setTimeout(() => {
    items = items.filter((item) => item.id !== id)
    emit()
  }, NOTIFY_TTL_MS)
}

/** 全站通知 API：Controller 与 useToast 统一入口。 */
export const notify = {
  push,
  info: (message: string) => push(message, 'info'),
  success: (message: string) => push(message, 'success'),
  warn: (message: string) => push(message, 'warn'),
  error: (message: string) => push(message, 'error'),
  /** 订阅队列变化；返回取消订阅函数。 */
  subscribe: (listener: Listener): (() => void) => {
    listeners.add(listener)
    listener(items.map((item) => ({ ...item })))
    return () => {
      listeners.delete(listener)
    }
  },
}
