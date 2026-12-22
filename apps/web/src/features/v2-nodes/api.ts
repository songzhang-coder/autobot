/**
 * v2 节点管理 API 客户端：只做 REST 调用与信封解包，行为口径与 shared/api 一致。
 *
 * 安全口径：明文令牌（`token` 字段）只在「创建节点 / 轮换令牌」的响应里出现一次，
 * 由调用方交给一次性弹层显示；本模块不写 localStorage / sessionStorage / console，
 * 也不把令牌拼进 URL。
 */

import { apiErrorMessage, httpOriginForApi, parseApiList, parseApiResponse } from '@/shared/api'
import { nodeAuditQuery, nodeNameError } from './nodeModel'

export type NodeTokenView = {
  id: string
  nodeId: string
  tokenPrefix: string
  createdAt: string
  lastUsedAt?: string | null
  revokedAt?: string | null
  expiresAt?: string | null
  rotatedFrom?: string
  /** 仅创建/轮换响应里出现一次。 */
  token?: string
}

export type NodeView = {
  id: string
  nodeId: string
  ownerUserId?: string
  name: string
  platform?: string
  version?: string
  protocolVersion?: number
  capabilities?: string[]
  status: string
  online: boolean
  lastSeenAt?: string | null
  connectedAt?: string | null
  createdAt?: string
  updatedAt?: string
  tokens: NodeTokenView[]
  assignedBotCount: number
}

export type AssignedBot = {
  botId: string
  title: string
  ownerNodeId: string
  configVersion: number
  leaseExpiresAt?: string | null
}

export type NodeAuditRow = {
  id: number
  nodeId: string
  userId: string
  eventType: string
  detail: Record<string, unknown>
  createdAt: string
}

export type NodeAuditPage = {
  items: NodeAuditRow[]
  nextBeforeId: number
}

export type AuditQueryInput = {
  limit: number
  beforeId?: number
  eventType?: string
}

export type PromptResult = {
  turnId?: string
  sessionId?: string
  queued?: boolean
  nodeId?: string
}

/** 节点接口失败文案：404 不区分「不存在/不是自己的」，避免泄露他人节点。 */
export function nodeApiErrorText(status: number, message: string): string {
  const raw = String(message || '').trim()
  if (status === 401) return '登录已过期或未登录，请重新登录后重试。'
  if (status === 403) return '当前账号没有权限执行该操作。'
  if (status === 404) return '节点不存在，或不属于当前登录账号（可能已被删除）。'
  if (status === 400 && raw) return raw
  if (raw && !/^http \d{3}$/i.test(raw)) return raw
  return apiErrorMessage({ status, statusText: '' }, null)
}

function apiBase(path: string): string {
  return new URL(path, httpOriginForApi() + '/').toString()
}

async function parseOrThrow<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(nodeApiErrorText(res.status, body?.message || ''))
  }
  return parseApiResponse<T>(res)
}

async function request<T>(path: string, init?: { method?: string; body?: unknown }): Promise<T> {
  const opts: RequestInit = {
    method: init?.method || 'GET',
    credentials: 'include',
    cache: 'no-store',
  }
  if (init?.body !== undefined) {
    opts.headers = { 'Content-Type': 'application/json' }
    opts.body = JSON.stringify(init.body)
  }
  return parseOrThrow<T>(await fetch(apiBase(path), opts))
}

function nodePath(ref: string): string {
  return `/api/runtime/nodes/${encodeURIComponent(String(ref || '').trim())}`
}

/** 节点列表（含 online / assignedBotCount / 令牌元数据，永不含明文）。 */
export async function listNodes(): Promise<NodeView[]> {
  const res = await fetch(apiBase('/api/runtime/nodes'), { credentials: 'include', cache: 'no-store' })
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(nodeApiErrorText(res.status, body?.message || ''))
  }
  const { items } = await parseApiList<NodeView>(res)
  return items
}

export async function getNode(ref: string): Promise<NodeView> {
  return request<NodeView>(nodePath(ref))
}

/** 创建节点：返回 node + 仅本次可见的明文令牌。 */
export async function createNode(input: {
  nodeId: string
  name: string
}): Promise<{ node: NodeView; token?: NodeTokenView }> {
  const result = await request<{ node: NodeView; token?: NodeTokenView }>('/api/runtime/nodes', {
    method: 'POST',
    body: input,
  })
  return result
}

/** 改名（PATCH）：本地先按 1..64 校验，避免无意义的网关往返。 */
export async function renameNode(ref: string, name: string): Promise<NodeView> {
  const localError = nodeNameError(name)
  if (localError) throw new Error(localError)
  return request<NodeView>(nodePath(ref), { method: 'PATCH', body: { name: String(name).trim() } })
}

/** 签发 / 轮换令牌：rotate=true 会吊销该节点其余活跃令牌。 */
export async function rotateNodeToken(ref: string, rotate = true): Promise<NodeTokenView> {
  const result = await request<{ token: NodeTokenView }>(nodePath(ref) + '/tokens', {
    method: 'POST',
    body: { rotate },
  })
  return result.token
}

export async function revokeNodeToken(ref: string, tokenId: string): Promise<void> {
  await request(nodePath(ref) + '/tokens/' + encodeURIComponent(String(tokenId || '').trim()), {
    method: 'DELETE',
  })
}

export async function listNodeBots(ref: string): Promise<AssignedBot[]> {
  const res = await fetch(apiBase(nodePath(ref) + '/bots'), { credentials: 'include', cache: 'no-store' })
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(nodeApiErrorText(res.status, body?.message || ''))
  }
  const { items } = await parseApiList<AssignedBot>(res)
  return items
}

/** 把 bot 指派到节点（POST）；离线时用于「改派到在线节点」。 */
export async function assignNodeBot(ref: string, botId: string): Promise<AssignedBot[]> {
  const result = await request<{ assigned: AssignedBot[] }>(nodePath(ref) + '/bots', {
    method: 'POST',
    body: { botId: String(botId || '').trim() },
  })
  return result.assigned
}

export async function unassignNodeBot(ref: string, botId: string): Promise<void> {
  await request(nodePath(ref) + '/bots/' + encodeURIComponent(String(botId || '').trim()), {
    method: 'DELETE',
  })
}

/** 审计查询：id DESC 分页，detail 已由服务端脱敏。 */
export async function listNodeAudit(ref: string, query: AuditQueryInput): Promise<NodeAuditPage> {
  const search = nodeAuditQuery(query)
  const result = await request<{ items: NodeAuditRow[]; nextBeforeId?: number | null }>(
    nodePath(ref) + '/audit?' + search,
  )
  return {
    items: Array.isArray(result.items) ? result.items : [],
    nextBeforeId: typeof result.nextBeforeId === 'number' ? result.nextBeforeId : 0,
  }
}

/** 内部调试：向节点下发一条 prompt（仅用于自测/排障）。 */
export async function runNodePrompt(
  ref: string,
  input: { botId: string; text: string; sessionId?: string; idempotencyKey?: string },
): Promise<PromptResult> {
  return request<PromptResult>(nodePath(ref) + '/prompt', {
    method: 'POST',
    body: {
      botId: String(input.botId || '').trim(),
      text: String(input.text || ''),
      sessionId: input.sessionId || '',
      idempotencyKey: input.idempotencyKey || '',
    },
  })
}

/** 列表里的节点名展示：超过 12 个字符截断（标题过长会挤坏详情栏）。 */
export function previewNodeName(name: string): string {
  const runes = [...String(name || '')]
  if (runes.length <= 12) return runes.join('')
  return runes.slice(0, 12).join('') + '…'
}

export const NODE_AUDIT_PAGE_SIZE = 50

export { nodeAuditQuery }
