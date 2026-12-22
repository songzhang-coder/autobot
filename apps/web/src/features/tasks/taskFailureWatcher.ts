/**
 * R11 / O4b：Web 内失败通知（轮询失败 run → Toast；同 run 去重；点击定位任务历史）。
 * IM 通知不在此实现：依赖 R12 / O2 的渠道能力，后续接入（见 docs/v2.md §31.5）。
 */

import { listNodeBots, listNodes } from '@/features/v2-nodes/api'
import {
  formatTaskRelativeTime,
  taskErrorSummary,
  taskRunKey,
  type WakeHistoryView,
  type WakeRunView,
} from './taskHistoryModel'

export const TASK_FAILURE_SEEN_KEY = 'autobot.taskFailures.seen'
const SEEN_MAX = 200
export const POLL_INTERVAL_MS = 60_000
export const FIRST_POLL_DELAY_MS = 15_000
const MAX_NODES = 5
const MAX_BOTS = 20
const MAX_NOTICES_PER_POLL = 3

export type TaskFailureNotice = {
  key: string
  runId: string
  botId: string
  message: string
  level: 'error'
}

export function taskFailureMessage(
  botTitle: string,
  run: Pick<WakeRunView, 'lastError' | 'startedAt' | 'finishedAt'>,
  nowSec: number,
): string {
  const title = String(botTitle || '').trim() || '未命名助手'
  const error = taskErrorSummary(run.lastError, 80)
  const ts = run.finishedAt || run.startedAt || 0
  return `助手「${title}」唤醒失败：${error}（${formatTaskRelativeTime(ts, nowSec)}）`
}

export function taskFailureNotice(
  botTitle: string,
  run: WakeRunView,
  nowSec: number,
): TaskFailureNotice {
  return {
    key: taskRunKey(run),
    runId: run.wakeId,
    botId: run.botId,
    message: taskFailureMessage(botTitle, run, nowSec),
    level: 'error',
  }
}

function safeStorage(storage?: Storage | null): Storage | null {
  if (storage) return storage
  try {
    if (typeof window !== 'undefined' && window.localStorage) return window.localStorage
  } catch {
    // 隐私模式/无 localStorage 时静默降级为不持久化。
  }
  return null
}

export function loadSeenFailureRuns(storage?: Storage | null): string[] {
  const store = safeStorage(storage)
  if (!store) return []
  try {
    const raw = store.getItem(TASK_FAILURE_SEEN_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.map((v) => String(v || '')).filter(Boolean) : []
  } catch {
    return []
  }
}

export function markSeenFailureRuns(keys: string[], storage?: Storage | null): void {
  const store = safeStorage(storage)
  if (!store) return
  const merged = [...loadSeenFailureRuns(store), ...keys.map((k) => String(k || '')).filter(Boolean)]
  const deduped: string[] = []
  for (const key of merged) {
    const idx = deduped.indexOf(key)
    if (idx >= 0) deduped.splice(idx, 1)
    deduped.push(key)
  }
  const capped = deduped.slice(-SEEN_MAX)
  try {
    store.setItem(TASK_FAILURE_SEEN_KEY, JSON.stringify(capped))
  } catch {
    // 写入失败不影响通知本身。
  }
}

export function pickNewFailures(runs: WakeRunView[], seenKeys: string[]): WakeRunView[] {
  const seen = new Set(seenKeys)
  return runs.filter((run) => {
    if (String(run.status || '') !== 'failed') return false
    return !seen.has(taskRunKey(run))
  })
}

type WatcherDeps = {
  listNodes: typeof listNodes
  listNodeBots: typeof listNodeBots
  fetchHistory: (nodeId: string, botId: string) => Promise<WakeHistoryView>
  notifyFailure: (notice: TaskFailureNotice) => void
  onOpen: (runId: string) => void
  now?: () => number
}

/** 执行一轮失败轮询；返回本轮新通知（便于测试/日志）。 */
export async function pollTaskFailuresOnce(deps: WatcherDeps): Promise<TaskFailureNotice[]> {
  const notices: TaskFailureNotice[] = []
  const nodes = await deps.listNodes()
  for (const node of nodes.filter((n) => n.online).slice(0, MAX_NODES)) {
    let bots: Awaited<ReturnType<typeof listNodeBots>> = []
    try {
      bots = await deps.listNodeBots(node.id)
    } catch {
      continue
    }
    for (const bot of bots.slice(0, MAX_BOTS)) {
      let data: WakeHistoryView
      try {
        data = await deps.fetchHistory(node.id, bot.botId)
      } catch {
        continue
      }
      const seen = loadSeenFailureRuns()
      const fresh = pickNewFailures(data.runs, seen).slice(0, MAX_NOTICES_PER_POLL)
      for (const run of fresh) {
        const notice = taskFailureNotice(bot.title || bot.botId, run, (deps.now ? deps.now() : Date.now()) / 1000)
        markSeenFailureRuns([notice.key])
        deps.notifyFailure(notice)
        notices.push(notice)
      }
    }
  }
  return notices
}
