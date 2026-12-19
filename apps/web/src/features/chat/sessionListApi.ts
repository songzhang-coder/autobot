/**
 * 会话列表 REST 客户端：列历史会话、新建会话、归档会话。
 *
 * 后端契约（apps/server/internal/session/module.go）：
 *   agent 概念已移除：归属按 cookie 里的登录用户单租户过滤。
 *   GET    /api/sessions?limit=&offset=        → 列表（data 数组；botId 为空的普通会话）
 *   POST   /api/sessions   body { userId, sessionId?, firstPrompt? } → { sessionId }
 *   DELETE /api/sessions?sessionId=<id>         → 204
 *   POST   /api/sessions/archive?sessionId=<id> → { sessionId, archived: true }
 *   DELETE /api/sessions/archive?sessionId=<id> → { sessionId, archived: false }
 *
 * 列表项字段见 sessionListItemFromDB：
 *   id / userId / summary / lastModified(ms) / eventCount / customTitle / aiTitle /
 *   firstPrompt / createdAt(ms) / running / status / lastError
 */

import { httpOriginForApi, parseApiResponse, parseApiList } from '@/shared/api'
import { sessionArchiveError } from './sessionArchiveError'
import { notifySessionListChanged } from '@/shared/sessionListEvents'

export type SessionListItem = {
  /** 会话 id */
  id?: string
  /** 归属用户 id */
  userId?: string
  /** 空字符串为普通会话，否则为对应 Bot 的主会话 */
  botId?: string
  /** 用户自定义标题（可能为空） */
  customTitle?: string
  /** LLM 自动生成的标题（可能为空） */
  aiTitle?: string
  /** 第一条用户提问，用于摘要兜底 */
  firstPrompt?: string
  /** 最后修改时间（ms 时间戳） */
  lastModified?: number
  /** 创建时间（ms 时间戳） */
  createdAt?: number
  /** 事件计数（可空） */
  eventCount?: number
  /** 是否有 turn 正在跑 */
  running?: boolean
  status?: string
  lastError?: string
  /** 会话绑定的工作环境 id（WS_WORKSPACE_DEVICE） */
  workspaceDevice?: string
  /** 工作环境展示名 */
  workspaceLabel?: string
}

/** 取列表项的会话 id。 */
export function sessionIdOf(item: SessionListItem): string {
  return String(item?.id ?? '').trim()
}

/**
 * 清洗兜底标题：去掉 markdown/编号/包裹符号与多余空白。
 * 业务语义：firstPrompt 是原文，直接展示会出现「1. **分析请求：** …」这种标题，
 * 兜底路径统一先清洗再截断。
 */
export function sanitizeSessionTitleText(raw: string, max = 30): string {
  let text = String(raw ?? '').trim()
  const channel = text.match(/^<channel\s+[^>]*>\s*([\s\S]*?)\s*<\/channel>\s*$/i)
  if (channel) text = channel[1] ?? ''
  text = text.replace(/\s+/g, ' ').trim()
  // 注入型上下文（IDE/hook/system-reminder）不是用户提问，不能当标题。
  if (!text || text.startsWith('<')) return ''
  text = text.replace(/^(\d+[.、)）]|[-*•·])\s*/, '')
  text = text.replace(/\*\*|__|`|#|\||\*/g, '').trim()
  text = text.replace(/^["'“”‘’「」『』【】《》()（）[\]]+/, '')
  text = text.replace(/["'“”‘’「」『』【】《》()（）[\]]+$/, '').trim()
  text = text.replace(/[。．.,，;；:：、!！?？~～-]+$/, '').trim()
  // 模板式短标签：「分析请求：正文」「输入：正文」→「正文」。
  for (let guard = 0; guard < 4; guard += 1) {
    const idx = text.search(/[：:]/)
    if (idx <= 0) break
    const head = text.slice(0, idx).trim()
    const tail = text.slice(idx + 1).trim()
    if (Array.from(head).length > 8 || Array.from(tail).length < 2) break
    text = tail
  }
  if (!text) return ''
  const runes = Array.from(text)
  return runes.length > max ? runes.slice(0, max).join('') : text
}

/** 取列表项的展示标题：customTitle（用户改名）> aiTitle（模型生成）> firstPrompt > '新会话'。 */
export function sessionListTitle(item: SessionListItem): string {
  const custom = String(item?.customTitle ?? '').trim()
  if (custom) return custom
  const ai = String(item?.aiTitle ?? '').trim()
  if (ai && aiTitleUsable(ai)) return ai
  const first = sanitizeSessionTitleText(String(item?.firstPrompt ?? ''))
  if (first) return first
  return '新会话'
}

/** AI 标题里出现占位符/模板残留（模型照抄提示词，如 "<标题>」 这是标题"）时视为不可用，回落原文兜底。 */
function aiTitleUsable(title: string): boolean {
  return !/[<>]/.test(title) && !title.includes('这是标题')
}

/** 拉取当前登录用户的历史会话列表（归属按 cookie 单租户过滤）。 */
export async function fetchSessionList(
  _userId?: string,
  limit = 50,
  offset = 0,
): Promise<SessionListItem[]> {
  const url = new URL('/api/sessions', httpOriginForApi() + '/')
  url.searchParams.set('limit', String(limit))
  url.searchParams.set('offset', String(offset))
  const res = await fetch(url.toString(), { credentials: 'include' })
  const { items } = await parseApiList<SessionListItem>(res)
  return items
}

/**
 * 生成一个客户端会话 id。
 *
 * 服务端 POST /api/sessions 支持显式 sessionId（apps/server session.createSession
 * → AttachSession），配合它可以让「创建」天然幂等：同 id 重试不会多出一条会话。
 */
export function newSessionId(): string {
  return crypto.randomUUID()
}

/**
 * 新建会话：返回 sessionId。归属为 cookie 里的登录用户。
 *
 * 这是全站唯一的建会话入口（web / 桌面宿主同一套逻辑）：
 * - `sessionId` 传客户端预生成 id 时幂等；
 * - `firstPrompt` 为首条提示词时一并写入，列表立刻用它作标题兜底；
 * - 成功后广播一次会话集合变更，左栏列表据此刷新，
 *   避免「后台建了会话但列表不知道」。
 */
export async function createSession(
  userId?: string,
  sessionId?: string,
  firstPrompt?: string,
): Promise<string> {
  const url = new URL('/api/sessions', httpOriginForApi() + '/')
  const preset = String(sessionId ?? '').trim()
  const prompt = String(firstPrompt ?? '').trim()
  const payload: Record<string, string> = {}
  if (userId) payload.userId = userId
  if (preset) payload.sessionId = preset
  if (prompt) payload.firstPrompt = prompt
  const res = await fetch(url.toString(), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    credentials: 'include',
    body: JSON.stringify(payload),
  })
  const body = await parseApiResponse<{ sessionId?: string }>(res)
  const sid = String(body?.sessionId ?? '').trim()
  if (!sid) throw new Error('未返回 sessionId')
  notifySessionListChanged()
  return sid
}

/**
 * 归档会话（按 sessionId）：后端只置 archived_at，事件/标题/覆盖全部保留，列表不再返回。
 * 宿主聊天 composer 的「归档当前会话」按钮与左栏「已归档」恢复弹层走这里——
 * 不可见但可恢复，不是物理删除；失败经 sessionArchiveError 转成可操作中文。
 */
export async function archiveSession(sessionId: string): Promise<void> {
  const sid = String(sessionId || '').trim()
  if (!sid) throw new Error('sessionId 为空')
  const url = new URL('/api/sessions/archive', httpOriginForApi() + '/')
  url.searchParams.set('sessionId', sid)
  const res = await fetch(url.toString(), {
    method: 'POST',
    credentials: 'include',
  })
  if (!res.ok && res.status !== 204) {
    const payload = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(sessionArchiveError('归档会话', res, payload))
  }
}

/** 取消归档，便于从 Bot 任务卡重新打开已结束的本轮会话。 */
export async function restoreSession(sessionId: string): Promise<void> {
  const sid = String(sessionId || '').trim()
  if (!sid) throw new Error('sessionId 为空')
  const url = new URL('/api/sessions/archive', httpOriginForApi() + '/')
  url.searchParams.set('sessionId', sid)
  const res = await fetch(url.toString(), {
    method: 'DELETE',
    credentials: 'include',
  })
  if (!res.ok && res.status !== 204) {
    const payload = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(sessionArchiveError('恢复会话', res, payload))
  }
}
