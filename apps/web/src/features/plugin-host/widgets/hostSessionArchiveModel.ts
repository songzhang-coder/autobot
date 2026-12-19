import type { ArchivedSessionEntry } from '@/features/chat/sessionArchiveStore'

export type SessionArchiveNotice = 'success' | 'error'

export type SessionArchiveDeps = {
  archive: (sessionId: string) => Promise<void>
  restore: (sessionId: string) => Promise<void>
  remember: (entry: ArchivedSessionEntry) => void
  forget: (sessionId: string) => void
  notify: (kind: SessionArchiveNotice, message: string) => void
  onArchived?: (sessionId: string) => void
  onRestored?: (sessionId: string) => void
  now?: () => number
}

function errorMessage(error: unknown, fallback: string): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return fallback
}

/** 归档当前会话：成功后记住归档项并提示可从左栏恢复；失败展示 sessionArchiveError 文案。 */
export async function runArchiveSession(
  sessionId: string,
  title: string,
  deps: SessionArchiveDeps,
): Promise<boolean> {
  const sid = String(sessionId || '').trim()
  if (!sid) {
    deps.notify('error', '归档会话失败：会话 id 为空')
    return false
  }
  try {
    await deps.archive(sid)
  } catch (error) {
    deps.notify('error', errorMessage(error, '归档会话失败：请稍后重试'))
    return false
  }
  deps.remember({
    id: sid,
    title: String(title || '').trim() || '已归档会话',
    archivedAt: (deps.now || Date.now)(),
  })
  deps.notify('success', '已归档会话，可在左栏「已归档」中恢复')
  deps.onArchived?.(sid)
  return true
}

/** 从归档箱恢复会话：成功后移除归档记录并提示；失败保留归档项并展示恢复失败文案。 */
export async function runRestoreSession(
  sessionId: string,
  deps: SessionArchiveDeps,
): Promise<boolean> {
  const sid = String(sessionId || '').trim()
  if (!sid) {
    deps.notify('error', '恢复会话失败：会话 id 为空')
    return false
  }
  try {
    await deps.restore(sid)
  } catch (error) {
    deps.notify('error', errorMessage(error, '恢复会话失败：请稍后重试'))
    return false
  }
  deps.forget(sid)
  deps.notify('success', '已恢复会话')
  deps.onRestored?.(sid)
  return true
}
