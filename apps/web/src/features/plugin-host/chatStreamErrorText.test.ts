import { describe, expect, test } from 'bun:test'
import { chatStreamErrorText } from './chatStreamErrorText'

describe('chatStreamErrorText', () => {
  test('explains session and host errors in Chinese', () => {
    const notFound = chatStreamErrorText('session not found')
    expect(notFound).toContain('会话不存在')
    expect(notFound).toContain('刷新页面')
    const notAttached = chatStreamErrorText('session is not attached')
    expect(notAttached).toContain('添加本机')
    expect(notAttached).toContain('设备在线')
    const host = chatStreamErrorText('linux host unavailable')
    expect(host).toContain('设备在线')
    expect(host).toContain('重试')
  })

  test('maps auth, permission, runtime and connection errors', () => {
    expect(chatStreamErrorText('unauthenticated')).toContain('重新登录')
    expect(chatStreamErrorText('forbidden')).toContain('没有权限')
    expect(chatStreamErrorText('plugin action runtime is not configured')).toContain('插件动作未启用')
    expect(chatStreamErrorText('Failed to fetch')).toContain('无法连接网关')
    expect(chatStreamErrorText('')).toContain('会话出错了')
    const unknown = chatStreamErrorText('boom')
    expect(unknown).toContain('boom')
    expect(unknown).toContain('稍后重试')
    expect(chatStreamErrorText('已有中文错误')).toBe('已有中文错误')
  })
})
