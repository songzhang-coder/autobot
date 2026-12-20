import { describe, expect, test } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { sessionCreateErrorText } from './sessionCreateErrorText'

describe('sessionCreateErrorText', () => {
  test('explains missing session id and connection failures', () => {
    expect(sessionCreateErrorText()).toContain('工作环境')
    expect(sessionCreateErrorText('')).toContain('重试')
    expect(sessionCreateErrorText(new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(sessionCreateErrorText('TypeError: Failed to fetch')).toContain('无法连接网关')
    expect(sessionCreateErrorText('timeout')).toContain('超时')
    expect(sessionCreateErrorText('HTTP 502')).toContain('网关')
  })

  test('maps auth, permission, conflict, http and host errors', () => {
    expect(sessionCreateErrorText('unauthenticated')).toContain('重新登录')
    expect(sessionCreateErrorText('forbidden')).toContain('没有创建会话的权限')
    expect(sessionCreateErrorText('HTTP 404')).toContain('升级网关')
    expect(sessionCreateErrorText('session already exists')).toContain('已存在')
    expect(sessionCreateErrorText('linux host unavailable')).toContain('设备在线')
    const other = sessionCreateErrorText('boom')
    expect(other).toContain('boom')
    expect(sessionCreateErrorText('已有中文原因')).toContain('已有中文原因')
  })

  test('HostChat routes session creation failures through the helper', () => {
    const src = readFileSync(join(import.meta.dir, 'widgets', 'HostChat.tsx'), 'utf8')
    expect(src).toContain('sessionCreateErrorText')
    expect(src).not.toContain("appNotifyController.error('创建会话失败')")
  })
})
