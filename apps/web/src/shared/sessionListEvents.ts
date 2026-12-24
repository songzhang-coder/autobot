/**
 * 会话集合变更广播。
 *
 * 新建 / 删除 / 工作环境切换等路径发出通知；订阅方自行 debounce 刷新。
 */

type SessionListListener = () => void

const listeners = new Set<SessionListListener>()

/** 通知订阅方：会话集合可能变化了（新建/删除/首次被附着）。 */
export function notifySessionListChanged(): void {
  for (const listener of [...listeners]) {
    try {
      listener()
    } catch {
      /* 单个订阅者异常不影响其它订阅者 */
    }
  }
}

/** 订阅会话集合变更广播；返回取消订阅函数。 */
export function onSessionListChanged(listener: SessionListListener): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}
