/**
 * R11 / O4b：任务历史页的失败轮询 Hook（组件层，不参与 bun test 的纯逻辑测试）。
 * 纯逻辑见 `taskFailureWatcher.ts`；IM 通知依赖 R12 / O2，暂不实现。
 */

import { useEffect } from 'react'
import { listNodeBots, listNodes } from '@/features/v2-nodes/api'
import { notify } from '@/shared/ui'
import { fetchWakeHistory } from './api'
import {
  FIRST_POLL_DELAY_MS,
  POLL_INTERVAL_MS,
  pollTaskFailuresOnce,
} from './taskFailureWatcher'

/** 任务历史页挂载时开启失败轮询；未登录/关闭时自动停止。 */
export function useTaskFailureWatcher(enabled: boolean, onOpen: (runId: string) => void): void {
  useEffect(() => {
    if (!enabled) return
    let cancelled = false
    const tick = () => {
      if (cancelled) return
      void pollTaskFailuresOnce({
        listNodes,
        listNodeBots,
        fetchHistory: (nodeId, botId) => fetchWakeHistory(nodeId, { botId, status: 'failed', limit: 5 }),
        notifyFailure: (notice) => notify.push(notice.message, 'error', { onClick: () => onOpen(notice.runId) }),
        onOpen,
      }).catch(() => {
        // 失败轮询是尽力而为：网络/权限错误不打扰用户，任务历史页会显示明确错误。
      })
    }
    const first = window.setTimeout(tick, FIRST_POLL_DELAY_MS)
    const timer = window.setInterval(tick, POLL_INTERVAL_MS)
    return () => {
      cancelled = true
      window.clearTimeout(first)
      window.clearInterval(timer)
    }
  }, [enabled, onOpen])
}
