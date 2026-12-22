/**
 * R11 / O4b：任务历史 API 客户端。
 * 查询经 `/api/runtime/nodes/<ref>/wake-history`；暂停/恢复/重跑复用 `/api/v2/wake-controls`。
 * 错误文案统一中文 + 下一步；不传任何 token/密钥。
 */

import { httpOriginForApi } from '@/shared/api'
import { taskHistoryQuery, type WakeHistoryView } from './taskHistoryModel'
import { taskApiFailureText, type TaskApiAction } from './taskFailureText'

export type WakeHistoryQuery = {
  botId: string
  status?: string
  queueStatus?: string
  limit?: number
}

function apiBase(path: string): string {
  return new URL(path, httpOriginForApi() + '/').toString()
}

function nodeWakePath(nodeId: string): string {
  return `/api/runtime/nodes/${encodeURIComponent(String(nodeId || '').trim())}/wake-history`
}

async function requestJson<T>(
  action: TaskApiAction,
  url: string,
  init?: { method?: string; body?: unknown },
): Promise<T> {
  const opts: RequestInit = {
    method: init?.method || 'GET',
    credentials: 'include',
    cache: 'no-store',
  }
  if (init?.body !== undefined) {
    opts.headers = { 'Content-Type': 'application/json' }
    opts.body = JSON.stringify(init.body)
  }
  let res: Response
  try {
    res = await fetch(url, opts)
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err)
    throw new Error(taskApiFailureText(action, 0, message))
  }
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(taskApiFailureText(action, res.status, body?.message || ''))
  }
  const payload = (await res.json().catch(() => null)) as { ok?: boolean; data?: T } | null
  if (!payload || payload.ok === false) {
    throw new Error(taskApiFailureText(action, res.status, ''))
  }
  return (payload.data !== undefined ? payload.data : payload) as T
}

/** 查询某个 bot 的唤醒记录、事件队列与暂停状态。 */
export async function fetchWakeHistory(nodeId: string, query: WakeHistoryQuery): Promise<WakeHistoryView> {
  const search = taskHistoryQuery({
    botId: query.botId,
    status: query.status,
    queueStatus: query.queueStatus,
    limit: query.limit,
  })
  const data = await requestJson<WakeHistoryView>(
    'load',
    apiBase(nodeWakePath(nodeId)) + '?' + search,
  )
  return {
    ...data,
    paused: data?.paused === true,
    runs: Array.isArray(data?.runs) ? data.runs : [],
    queue: Array.isArray(data?.queue) ? data.queue : [],
    counts: data?.counts || { runs: 0, queue: 0, failed: 0 },
  }
}

async function wakeControl(
  action: TaskApiAction,
  body: Record<string, unknown>,
): Promise<Record<string, unknown>> {
  return requestJson<Record<string, unknown>>(action, apiBase('/api/v2/wake-controls'), {
    method: 'POST',
    body,
  })
}

export async function pauseBotWake(botId: string): Promise<Record<string, unknown>> {
  return wakeControl('pause', { botId: String(botId || '').trim(), action: 'pause' })
}

export async function resumeBotWake(botId: string): Promise<Record<string, unknown>> {
  return wakeControl('resume', { botId: String(botId || '').trim(), action: 'resume' })
}

/** 按 runId 重跑（网关下发 wake.control{action:"rerun",wakeId}，runtime 入队 trigger_text）。 */
export async function rerunWakeRun(botId: string, wakeId: string): Promise<Record<string, unknown>> {
  return wakeControl('rerun', {
    botId: String(botId || '').trim(),
    action: 'rerun',
    wakeId: String(wakeId || '').trim(),
  })
}
