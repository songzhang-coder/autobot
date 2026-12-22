/**
 * Web 记忆页 API 客户端：经网关 `/api/runtime/nodes/<ref>/memories` 代理到 runtime 本地库。
 * 安全口径：新建不传 source（由 runtime 固定记为 web）；错误文案统一中文 + 下一步。
 */

import { httpOriginForApi } from '@/shared/api'
import { memoryQueryString, memoryValidationError, normalizeMemoryLayer } from './memoryModel'
import { memoryFailureText, memoryHttpFailureText, type MemoryFailureAction } from './memoryFailureText'

export type MemoryRow = {
  id: string
  botId: string
  layer: string
  key: string
  content: string
  source: string
  provenance: string
  createdAt: number
  updatedAt: number
  deletedAt?: number | null
}

export type MemoryListQuery = {
  botId: string
  layer?: string
  q?: string
  limit?: number
}

export type MemoryCreateInput = {
  botId: string
  layer: string
  key: string
  content: string
}

export type MemoryUpdateInput = {
  botId: string
  layer?: string
  key?: string
  content?: string
}

function apiBase(path: string): string {
  return new URL(path, httpOriginForApi() + '/').toString()
}

function memoryPath(nodeId: string, memoryId?: string): string {
  const base = `/api/runtime/nodes/${encodeURIComponent(String(nodeId || '').trim())}/memories`
  if (memoryId === undefined) return base
  return `${base}/${encodeURIComponent(String(memoryId || '').trim())}`
}

async function requestMemory<T>(
  action: MemoryFailureAction,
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
    throw new Error(memoryFailureText(action, err))
  }
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as { message?: string } | null
    throw new Error(memoryHttpFailureText(action, res.status, body?.message || ''))
  }
  const payload = (await res.json().catch(() => null)) as { ok?: boolean; data?: T } | null
  if (!payload || payload.ok === false) {
    throw new Error(memoryHttpFailureText(action, res.status, ''))
  }
  return (payload.data !== undefined ? payload.data : payload) as T
}

export async function listMemories(nodeId: string, query: MemoryListQuery): Promise<MemoryRow[]> {
  const q = String(query.q ?? '').trim()
  const layer = normalizeMemoryLayer(String(query.layer ?? ''))
  const search = memoryQueryString({
    botId: query.botId,
    layer: layer || undefined,
    q: q || undefined,
    limit: query.limit,
  })
  const result = await requestMemory<{ items?: MemoryRow[] }>('search', `${apiBase(memoryPath(nodeId))}?${search}`)
  return Array.isArray(result?.items) ? result.items : []
}

export async function createMemory(nodeId: string, input: MemoryCreateInput): Promise<MemoryRow> {
  const localError = memoryValidationError({
    layer: input.layer,
    key: input.key ?? '',
    content: input.content,
  })
  if (localError) throw new Error(localError)
  const result = await requestMemory<{ item: MemoryRow }>('create', apiBase(memoryPath(nodeId)), {
    method: 'POST',
    body: {
      botId: String(input.botId || '').trim(),
      layer: normalizeMemoryLayer(input.layer),
      key: String(input.key ?? '').trim(),
      content: String(input.content ?? ''),
    },
  })
  return result.item
}

export async function updateMemory(nodeId: string, id: string, input: MemoryUpdateInput): Promise<MemoryRow> {
  const body: Record<string, string> = { botId: String(input.botId || '').trim() }
  if (input.layer !== undefined) body.layer = normalizeMemoryLayer(input.layer) || input.layer
  if (input.key !== undefined) body.key = String(input.key ?? '').trim()
  if (input.content !== undefined) {
    const localError = memoryValidationError({
      layer: input.layer || 'profile',
      key: '',
      content: input.content,
    })
    if (localError) throw new Error(localError)
    body.content = String(input.content ?? '')
  }
  if (!input.layer && input.key === undefined && input.content === undefined) {
    throw new Error('更新记忆至少需要修改内容、记忆层或 key 之一。')
  }
  const result = await requestMemory<{ item: MemoryRow }>('update', apiBase(memoryPath(nodeId, id)), {
    method: 'PATCH',
    body,
  })
  return result.item
}

export async function forgetMemory(nodeId: string, id: string, botId: string): Promise<boolean> {
  const search = new URLSearchParams({ botId: String(botId || '').trim() }).toString()
  const result = await requestMemory<{ forgotten?: boolean }>(
    'forget',
    `${apiBase(memoryPath(nodeId, id))}?${search}`,
    { method: 'DELETE' },
  )
  return result?.forgotten === true
}
