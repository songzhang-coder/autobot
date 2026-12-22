/**
 * R11 / O4b：任务历史页的纯逻辑（触发/状态标签、时间、摘要、查询串、深链）。
 * 不直接访问网络，便于 bun test 覆盖。
 */

export type WakeRunView = {
  wakeId: string
  botId: string
  sessionId?: string
  trigger: string
  eventId?: string | null
  rerunOf?: string | null
  status: string
  attempt?: number
  lastError?: string | null
  triggerText?: string | null
  scheduledAt?: number
  startedAt?: number
  finishedAt?: number | null
}

export type WakeQueueView = {
  queueId: string
  botId: string
  trigger: string
  eventId?: string | null
  rerunOf?: string | null
  status: string
  text?: string
  createdAt?: number
  consumedAt?: number | null
}

export type WakeHistoryCounts = {
  runs: number
  queue: number
  failed: number
}

export type WakeHistoryView = {
  botId: string
  paused: boolean
  pausedAt?: number | null
  nextWakeAt?: number | null
  runs: WakeRunView[]
  queue: WakeQueueView[]
  counts: WakeHistoryCounts
}

export const TASK_RUN_LIMIT = 50
export const TASK_RUN_LIMIT_MAX = 200

export const TASK_RUN_STATUS_OPTIONS: { value: string; label: string }[] = [
  { value: '', label: '全部状态' },
  { value: 'failed', label: '失败' },
  { value: 'running', label: '进行中' },
  { value: 'ok', label: '成功' },
  { value: 'cancelled', label: '已取消' },
]

export const TASK_QUEUE_STATUS_OPTIONS: { value: string; label: string }[] = [
  { value: '', label: '全部队列' },
  { value: 'pending', label: '排队中' },
  { value: 'paused', label: '已暂停' },
  { value: 'consumed', label: '已消费' },
  { value: 'done', label: '已完成' },
  { value: 'failed', label: '失败' },
]

const TRIGGER_LABELS: Record<string, string> = {
  scheduled: '定时',
  event: '事件',
  rerun: '重跑',
  manual: '手动',
}

const STATUS_LABELS: Record<string, string> = {
  running: '进行中',
  ok: '成功',
  failed: '失败',
  cancelled: '已取消',
  pending: '排队中',
  paused: '已暂停',
  consumed: '已消费',
  done: '已完成',
}

export function wakeTriggerLabel(trigger: string): string {
  const key = String(trigger || '').trim()
  return TRIGGER_LABELS[key] || key || '未知'
}

export function wakeStatusLabel(status: string): string {
  const key = String(status || '').trim()
  return STATUS_LABELS[key] || key || '未知'
}

export function wakeStatusTone(status: string): 'ok' | 'warn' | 'error' | 'muted' {
  switch (String(status || '').trim()) {
    case 'ok':
    case 'done':
      return 'ok'
    case 'running':
    case 'pending':
    case 'paused':
    case 'consumed':
      return 'warn'
    case 'failed':
      return 'error'
    default:
      return 'muted'
  }
}

/** 相对时间：只用整数单位，夹具可注入 now。 */
export function formatTaskRelativeTime(ts: number | null | undefined, now: number): string {
  if (typeof ts !== 'number' || !Number.isFinite(ts) || ts <= 0) return '—'
  const diff = Math.max(0, Math.floor(now - ts))
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  return `${Math.floor(diff / 86400)} 天前`
}

/** 绝对时间（UTC，分钟精度），用于 tooltip/详情。 */
export function formatTaskAbsoluteTime(ts: number | null | undefined): string {
  if (typeof ts !== 'number' || !Number.isFinite(ts) || ts <= 0) return '—'
  const iso = new Date(ts * 1000).toISOString()
  return iso.slice(0, 16).replace('T', ' ') + ' UTC'
}

export function taskErrorSummary(error: string | null | undefined, max = 120): string {
  const text = String(error || '').trim()
  if (!text) return '—'
  const chars = [...text]
  if (chars.length <= max) return text
  return chars.slice(0, max).join('') + '…'
}

export function taskTriggerSummary(text: string | null | undefined, max = 120): string {
  const value = String(text || '').trim()
  if (!value) return '—'
  const chars = [...value]
  if (chars.length <= max) return value
  return chars.slice(0, max).join('') + '…'
}

export function taskCountsText(data: Pick<WakeHistoryView, 'runs' | 'queue' | 'counts'>): string {
  const counts = data.counts || { runs: 0, queue: 0, failed: 0 }
  return `${counts.runs ?? 0} 条记录 · ${counts.queue ?? 0} 个排队 · ${counts.failed ?? 0} 次失败`
}

export function taskRunKey(run: Pick<WakeRunView, 'wakeId' | 'botId'>): string {
  const wakeId = String(run.wakeId || '').trim()
  const botId = String(run.botId || '').trim()
  return botId ? `${botId}:${wakeId}` : wakeId
}

export function normalizeTaskStatusFilter(raw: string): string {
  const key = String(raw || '').trim()
  return TASK_RUN_STATUS_OPTIONS.some((opt) => opt.value === key) ? key : ''
}

export function taskHistoryQuery(query: {
  botId: string
  status?: string
  queueStatus?: string
  limit?: number
}): string {
  const params = new URLSearchParams()
  params.set('botId', String(query.botId || '').trim())
  const status = normalizeTaskStatusFilter(query.status || '')
  if (status) params.set('status', status)
  const queueStatus = String(query.queueStatus || '').trim()
  if (queueStatus) params.set('queueStatus', queueStatus)
  const rawLimit = Number(query.limit ?? TASK_RUN_LIMIT)
  const limit = Number.isFinite(rawLimit)
    ? Math.min(TASK_RUN_LIMIT_MAX, Math.max(1, Math.floor(rawLimit)))
    : TASK_RUN_LIMIT
  params.set('limit', String(limit))
  return params.toString()
}

export function isTasksPath(pathname: string): boolean {
  const normalized = String(pathname || '').replace(/\/+$/, '')
  return normalized === '/tasks'
}

export function tasksRunIdFromSearch(search: string): string {
  try {
    const params = new URLSearchParams(String(search || ''))
    return String(params.get('run') || '').trim()
  } catch {
    return ''
  }
}

export function tasksPathForRun(runId?: string | null): string {
  const id = String(runId || '').trim()
  return id ? `/tasks?run=${encodeURIComponent(id)}` : '/tasks'
}
