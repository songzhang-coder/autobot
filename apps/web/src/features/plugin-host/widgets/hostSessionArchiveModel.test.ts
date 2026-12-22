import { describe, expect, it } from 'bun:test'
import {
  archivedRestoreButtonLabel,
  archivedRestoreFailureText,
  archivedSessionsEmptyHint,
  runArchiveSession,
  runRestoreSession,
  type SessionArchiveDeps,
} from './hostSessionArchiveModel'

function deps(overrides: Partial<SessionArchiveDeps> = {}) {
  const events: string[] = []
  const base: SessionArchiveDeps = {
    archive: async () => undefined,
    restore: async () => undefined,
    remember: (entry) => events.push(`remember:${entry.id}:${entry.title}`),
    forget: (id) => events.push(`forget:${id}`),
    notify: (kind, message) => events.push(`notify:${kind}:${message}`),
    onArchived: (id) => events.push(`archived:${id}`),
    onRestored: (id) => events.push(`restored:${id}`),
    now: () => 123,
    ...overrides,
  }
  return { base, events }
}

describe('hostSessionArchiveModel', () => {
  it('archives a session, remembers it, and reports recoverable success', async () => {
    const { base, events } = deps()
    const ok = await runArchiveSession('s1', '', base)
    expect(ok).toBe(true)
    expect(events).toEqual([
      'remember:s1:已归档会话',
      'notify:success:已归档会话，可在左栏「已归档」中恢复',
      'archived:s1',
    ])
  })

  it('shows the sessionArchiveError message when archiving fails', async () => {
    const { base, events } = deps({
      archive: async () => {
        throw new Error('归档会话失败：网关内部错误，请稍后重试')
      },
    })
    const ok = await runArchiveSession('s1', '标题', base)
    expect(ok).toBe(false)
    expect(events).toEqual(['notify:error:归档会话失败：网关内部错误，请稍后重试'])
  })

  it('restores an archived session and removes it from the archive list', async () => {
    const { base, events } = deps()
    const ok = await runRestoreSession('s2', base)
    expect(ok).toBe(true)
    expect(events).toEqual([
      'forget:s2',
      'notify:success:已恢复会话',
      'restored:s2',
    ])
  })

  it('shows the restore failure message and keeps the archived entry', async () => {
    const { base, events } = deps({
      restore: async () => {
        throw new Error('恢复会话失败：接口或资源不存在，请确认网关与页面版本一致')
      },
    })
    const ok = await runRestoreSession('s2', base)
    expect(ok).toBe(false)
    expect(events).toEqual([
      'notify:error:恢复会话失败：接口或资源不存在，请确认网关与页面版本一致',
    ])
  })

  it('explains the empty archive box and how to archive a session', () => {
    const hint = archivedSessionsEmptyHint()
    expect(hint).toContain('暂无已归档会话')
    expect(hint).toContain('归档')
    expect(hint).toContain('恢复')
  })

  it('turns a failed archive restore into an inline retry hint', () => {
    expect(archivedRestoreButtonLabel(false)).toBe('恢复')
    expect(archivedRestoreButtonLabel(true)).toBe('重试')
    expect(archivedRestoreFailureText('恢复会话失败：网关暂时不可用，请稍候重试')).toContain('重试')
    expect(archivedRestoreFailureText('')).toContain('恢复会话失败')
    expect(archivedRestoreFailureText('')).toContain('重试')
  })

  it('turns a raw network failure while archiving into Chinese cause and next step', async () => {
    const { base, events } = deps({
      archive: async () => {
        throw new TypeError('Failed to fetch')
      },
    })
    const ok = await runArchiveSession('s1', '标题', base)
    expect(ok).toBe(false)
    expect(events).toHaveLength(1)
    expect(events[0]).toContain('归档会话失败')
    expect(events[0]).toContain('无法连接网关')
    expect(events[0]).toContain('重试')
  })

  it('turns a raw network failure while restoring into Chinese cause and next step', async () => {
    const { base, events } = deps({
      restore: async () => {
        throw new TypeError('Failed to fetch')
      },
    })
    const ok = await runRestoreSession('s2', base)
    expect(ok).toBe(false)
    expect(events).toHaveLength(1)
    expect(events[0]).toContain('恢复会话失败')
    expect(events[0]).toContain('无法连接网关')
  })
})
