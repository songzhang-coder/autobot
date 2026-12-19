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

/** 归档箱空态说明：告诉用户如何产生已归档会话以及可在此恢复。 */
export function archivedSessionsEmptyHint(): string {
  return '暂无已归档会话：在聊天输入框旁点击「归档」后，会话会出现在这里，可随时恢复。'
}

/** 归档项恢复按钮文案：上次恢复失败时改为「重试」，引导用户再次操作。 */
export function archivedRestoreButtonLabel(failed: boolean): string {
  return failed ? '重试' : '恢复'
}

/** 恢复失败后的行内提示：保留具体失败原因并给出下一步（可点击重试）。 */
export function archivedRestoreFailureText(message: string): string {
  const text = String(message || '').trim() || '恢复会话失败：请稍后重试'
  return `${text}；可点击「重试」再次恢复。`
}
