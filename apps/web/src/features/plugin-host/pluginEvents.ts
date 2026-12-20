/**
 * 宿主界面发事件：经网关在会话里匹配订阅者并投递。
 * 打开文件 / 目录由 filesNavigateUi 本窗开页签并投递；表单类仍可走 plugin.call。
 * 请求有多个订阅者时让用户选「打开方式」；没有订阅者时按事件执行宿主自己的处理。
 */
import type { EventMode, KnownEvent, KnownEvents } from '@auto-ai/plugin-sdk/events'
import { parseApiResponse } from '@/shared/api'
import { sessionApiUrl } from '@/shared/sessionApiUrl'
import { requestChoice } from '@/shared/ui'
import { getCurrentSessionId } from '@/features/workbench/WorkbenchRuntime'
import { appNotifyController } from '@/features/workbench/AppNotifyController'
import { normalizeOpenUrl } from './openUrl'
import { pluginEventErrorText } from './pluginEventErrorText'

type Candidate = { plugin: string; action: string; title?: string }

type EventResult = {
  result?: Record<string, unknown>
  candidates?: Candidate[]
  delivered: number
  noSubscriber?: boolean
}

type EventBody = {
  event: string
  payload: Record<string, unknown>
  mode: EventMode
  choose?: boolean
  plugin?: string
  action?: string
}

async function post(sessionId: string, body: EventBody): Promise<EventResult> {
  const res = await fetch(sessionApiUrl('/api/sessions/events', sessionId), {
    method: 'POST',
    credentials: 'include',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify(body),
  })
  return parseApiResponse<EventResult>(res)
}

async function choose(rows: Candidate[]): Promise<Candidate | null> {
  const value = await requestChoice({
    title: '打开方式',
    message: '选择用来处理的插件',
    options: rows.map((row) => ({
      value: row.plugin + ':' + row.action,
      label: row.title || row.plugin,
      description: row.plugin,
    })),
  })
  return rows.find((row) => row.plugin + ':' + row.action === value) || null
}

/** 请求没有订阅者时宿主的处理；返回 false 表示宿主也处理不了。 */
const UNHANDLED: Partial<Record<string, (payload: Record<string, unknown>) => boolean>> = {
  'url.open': (payload) => {
    window.open(String(payload.url), '_blank', 'noopener,noreferrer')
    return true
  },
}

/** 发事件前的参数整理；返回 null 表示参数无效。 */
const PREPARE: Partial<Record<string, (payload: Record<string, unknown>) => Record<string, unknown> | null>> = {
  'url.open': (payload) => {
    const url = normalizeOpenUrl(String(payload.url || ''))
    return url ? { url } : null
  },
}

/**
 * 在会话里发事件。request 返回订阅者的结果，用户取消选择或无人处理时为 null；notify 返回 null。
 */
export async function emitEvent<E extends KnownEvent>(
  event: E,
  payload: KnownEvents[E]['payload'],
  opts?: { mode?: EventMode; sessionId?: string },
): Promise<KnownEvents[E]['result'] | null>
export async function emitEvent(
  event: string,
  payload: Record<string, unknown>,
  opts?: { mode?: EventMode; sessionId?: string },
): Promise<Record<string, unknown> | null>
export async function emitEvent(
  event: string,
  payload: Record<string, unknown>,
  opts: { mode?: EventMode; sessionId?: string } = {},
): Promise<Record<string, unknown> | null> {
  const mode = opts.mode || 'request'
  const sessionId = opts.sessionId || getCurrentSessionId() || ''
  if (!sessionId) throw new Error('当前没有会话')
  const prepared = PREPARE[event] ? PREPARE[event]!(payload) : payload
  if (!prepared) throw new Error('参数无效')
  const body: EventBody = { event, payload: prepared, mode }
  if (mode === 'notify') {
    await post(sessionId, body)
    return null
  }
  let out = await post(sessionId, { ...body, choose: true })
  if (out.candidates?.length) {
    const picked = await choose(out.candidates)
    if (!picked) return null
    out = await post(sessionId, { ...body, plugin: picked.plugin, action: picked.action })
  }
  if (out.noSubscriber) {
    if (UNHANDLED[event]?.(prepared)) return null
    throw new Error('没有可以处理它的插件')
  }
  return out.result || {}
}

/** 界面点击触发的事件：失败原因直接提示给用户。 */
export function emitFromUi<E extends KnownEvent>(event: E, payload: KnownEvents[E]['payload']): void {
  emitEvent(event, payload).catch((err: unknown) => {
    // P56-A：事件发不出去时给中文原因与下一步，不再把英文原文丢给用户。
    appNotifyController.error(pluginEventErrorText(event, err))
  })
}

/** 网关 event.failed 信封：通知模式的订阅者在后台执行失败，把失败原因提示给用户。 */
export function notifyEventFailed(data: Record<string, unknown>): void {
  const plugin = String(data.plugin || '')
  const event = String(data.event || '')
  const error = String(data.error || '')
  // P56-A：后台订阅者处理失败时同样给中文原因与下一步（带上插件名便于定位）。
  appNotifyController.error(`插件 ${plugin} ${pluginEventErrorText(event, error)}`)
}
