import { useEffect, useState, type ReactNode } from 'react'
import { notify, type NotifyItem } from './notifyBus'

type ToastContextValue = {
  info: (msg: string) => void
  success: (msg: string) => void
  warn: (msg: string) => void
  error: (msg: string) => void
}

const NOTIFY_TOAST: ToastContextValue = {
  info: notify.info,
  success: notify.success,
  warn: notify.warn,
  error: notify.error,
}

type ToastProviderProps = {
  children: ReactNode
}

/**
 * 挂载通知栈；入队走 notify 总线，与 Controller 侧共用同一队列。
 */
export function ToastProvider({ children }: ToastProviderProps) {
  const [items, setItems] = useState<NotifyItem[]>([])

  useEffect(() => notify.subscribe(setItems), [])

  return (
    <>
      {children}
      <div
        id="debugNotifyStack"
        className="ds-toast-stack"
        aria-live="polite"
        aria-relevant="additions"
      >
        {items.map((item) => (
          <div
            key={item.id}
            className={'ds-toast-item ds-toast-item--' + item.level}
            role="status"
          >
            {item.onClick ? (
              <button
                type="button"
                className="ds-toast-action"
                onClick={() => item.onClick?.()}
              >
                {item.message}
              </button>
            ) : (
              item.message
            )}
          </div>
        ))}
      </div>
    </>
  )
}

/** 分级通知 API（notify 总线）。 */
export function useToast(): ToastContextValue {
  return NOTIFY_TOAST
}
