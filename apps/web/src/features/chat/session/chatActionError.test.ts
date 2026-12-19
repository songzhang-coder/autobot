import { describe, expect, it } from 'bun:test'
import { chatActionError } from './chatActionError'

describe('chatActionError', () => {
  it('turns a network failure into actionable Chinese guidance instead of TypeError text', () => {
    const text = chatActionError('撤回失败', new TypeError('Failed to fetch'))
    expect(text).toBe('撤回失败：无法连接网关：请确认网关进程在运行、网络可达，然后重试。')
    expect(text).not.toContain('TypeError')
    expect(text).not.toContain('Failed to fetch')
  })

  it('keeps a localized server message after the action label', () => {
    expect(chatActionError('加载会话内容失败', new Error('登录已过期或未登录，请重新登录后重试。'))).toBe(
      '加载会话内容失败：登录已过期或未登录，请重新登录后重试。',
    )
  })

  it('handles non-Error thrown values', () => {
    expect(chatActionError('历史回放失败', 'boom')).toBe('历史回放失败：boom')
  })

  it('falls back to a retry hint for empty errors and keeps a default label', () => {
    expect(chatActionError('', undefined)).toBe('操作失败：操作失败，请稍后重试。')
    expect(chatActionError('   ', new Error('Load failed'))).toBe(
      '操作失败：无法连接网关：请确认网关进程在运行、网络可达，然后重试。',
    )
  })
})
