const STORAGE_KEY = 'autobot.archived-sessions.v1'
const MAX_ENTRIES = 20

export type ArchivedSessionEntry = {
  id: string
  title: string
  archivedAt: number
}

const listeners = new Set<() => void>()

function storage(): Storage | null {
  try {
    if (typeof window === 'undefined') return null
    return window.localStorage
  } catch {
    return null
  }
}

function notifyChanged(): void {
  for (const listener of [...listeners]) {
    try {
      listener()
    } catch {
      /* 单个订阅者异常不影响其它订阅者 */
    }
  }
}

/** 解析本地归档记录：忽略坏 JSON 与缺 id 的行，按归档时间倒序。 */
export function parseArchivedSessions(raw: string | null | undefined): ArchivedSessionEntry[] {
  if (!raw) return []
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return []
  }
  if (!Array.isArray(parsed)) return []
  const out: ArchivedSessionEntry[] = []
  const seen = new Set<string>()
  for (const row of parsed) {
    if (!row || typeof row !== 'object') continue
    const obj = row as Record<string, unknown>
    const id = String(obj.id ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    const title = String(obj.title ?? '').trim()
    const archivedAt = Number(obj.archivedAt)
    out.push({ id, title, archivedAt: Number.isFinite(archivedAt) ? archivedAt : 0 })
  }
  return out.sort((a, b) => b.archivedAt - a.archivedAt)
}

/** 归档项展示名：标题为空时回落会话 id。 */
export function archivedSessionLabel(entry: ArchivedSessionEntry): string {
  return String(entry.title || '').trim() || entry.id
}

/** 写入一条归档记录：同 id 覆盖，按归档时间倒序，最多保留 MAX_ENTRIES 条。 */
export function upsertArchivedSession(
  list: ArchivedSessionEntry[],
  entry: ArchivedSessionEntry,
): ArchivedSessionEntry[] {
  const id = String(entry.id || '').trim()
  if (!id) return list
  const clean: ArchivedSessionEntry = {
    id,
    title: String(entry.title || '').trim(),
    archivedAt: Number.isFinite(entry.archivedAt) ? entry.archivedAt : 0,
  }
  return [clean, ...list.filter((row) => row.id !== id)]
    .sort((a, b) => b.archivedAt - a.archivedAt)
    .slice(0, MAX_ENTRIES)
}

/** 恢复成功后从归档记录移除。 */
export function removeArchivedSession(
  list: ArchivedSessionEntry[],
  sessionId: string,
): ArchivedSessionEntry[] {
  const id = String(sessionId || '').trim()
  return list.filter((row) => row.id !== id)
}

export function listArchivedSessions(): ArchivedSessionEntry[] {
  return parseArchivedSessions(storage()?.getItem(STORAGE_KEY))
}

export function rememberArchivedSession(sessionId: string, title = ''): void {
  const id = String(sessionId || '').trim()
  if (!id) return
  const next = upsertArchivedSession(listArchivedSessions(), {
    id,
    title,
    archivedAt: Date.now(),
  })
  try {
    storage()?.setItem(STORAGE_KEY, JSON.stringify(next))
  } catch {
    /* 本地存储不可用时仍允许本次会话内恢复 */
  }
  notifyChanged()
}

export function forgetArchivedSession(sessionId: string): void {
  const next = removeArchivedSession(listArchivedSessions(), sessionId)
  try {
    storage()?.setItem(STORAGE_KEY, JSON.stringify(next))
  } catch {
    /* 忽略存储异常 */
  }
  notifyChanged()
}

export function subscribeArchivedSessions(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}
