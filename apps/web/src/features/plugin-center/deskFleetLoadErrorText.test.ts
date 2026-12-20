import { describe, expect, it } from 'bun:test'
import { deskFleetLoadErrorText } from './deskFleetLoadErrorText'

// P61-A：云桌机群面板过去把所有加载失败都静默成「暂无远程 Worker」，
// 用户会以为是没设备，实际是网关过旧/无权限/网关 5xx。这里要求中文原因 + 下一步。
describe('deskFleetLoadErrorText', () => {
  it('tells users to upgrade the gateway when the fleet API is missing', () => {
    const text = deskFleetLoadErrorText({ status: 404 })
    expect(text).toContain('没有云桌机群接口')
    expect(text).toContain('升级')
    expect(text).toContain('重试')
  })

  it('asks for re-login or an admin account on auth failures', () => {
    for (const status of [401, 403]) {
      const text = deskFleetLoadErrorText({ status })
      expect(text).toContain('没有权限')
      expect(text).toContain('重新登录')
    }
  })

  it('points at gateway logs for server errors and retries', () => {
    const text = deskFleetLoadErrorText({ status: 503 })
    expect(text).toContain('HTTP 503')
    expect(text).toContain('网关日志')
    expect(text).toContain('重试')
  })

  it('handles throttling and unreachable gateways', () => {
    const throttled = deskFleetLoadErrorText({ status: 429 })
    expect(throttled).toContain('过于频繁')
    expect(throttled).toContain('重试')
    const offline = deskFleetLoadErrorText({})
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('网络可达')
  })

  it('keeps a safe fallback and the raw detail instead of dropping the failure', () => {
    const withDetail = deskFleetLoadErrorText({ status: 400, message: 'bad site' })
    expect(withDetail).toContain('读取云桌机群失败')
    expect(withDetail).toContain('bad site')
    expect(withDetail).toContain('重试')
    const fallback = deskFleetLoadErrorText({ status: 418 })
    expect(fallback).toContain('HTTP 418')
    expect(fallback).toContain('重试')
  })
})
