import { describe, expect, it } from 'bun:test'
import { permissionResponseFailureText } from './permissionResponseFailureText'

/**
 * P74-A：回传工具权限应答失败的中文指引。
 *
 * 过去 `finishHostPermission` 的 catch 只做 `toast.error('回传权限应答失败：' + errorText(err))`：
 * 断网时出现 `TypeError: Failed to fetch`，WS 已断开时出现 `Host WebSocket 未连接`，
 * 用户看不出「工具调用还在等」以及该重连还是该刷新。
 */
describe('permissionResponseFailureText', () => {
  it('turns network failures into a reconnect hint', () => {
    const text = permissionResponseFailureText('allow', new TypeError('Failed to fetch'))
    expect(text).toContain('权限应答没有送到')
    expect(text).toContain('刷新页面')
    expect(text).not.toContain('Failed to fetch')
    expect(text).not.toContain('TypeError')
  })

  it('explains a dropped host websocket instead of echoing the raw error', () => {
    const text = permissionResponseFailureText('deny', new Error('Host WebSocket 未连接'))
    expect(text).toContain('会话连接已断开')
    expect(text).toContain('自动重连')
    expect(text).not.toContain('Host WebSocket 未连接')
  })

  it('distinguishes expired login and finished requests', () => {
    expect(permissionResponseFailureText('allow', new Error('HTTP 401 Unauthorized'))).toContain(
      '重新登录',
    )
    expect(
      permissionResponseFailureText('allow', new Error('HTTP 404 request not found')),
    ).toContain('已结束')
  })

  it('mentions timeouts and unknown errors with a next step', () => {
    expect(permissionResponseFailureText('deny', new Error('timeout'))).toContain('重试')
    const unknown = permissionResponseFailureText('allow', new Error('boom'))
    expect(unknown).toContain('boom')
    expect(unknown).toContain('重试')
    expect(permissionResponseFailureText('allow', null)).toContain('重试')
  })

  it('keeps the allow/deny wording distinguishable', () => {
    expect(permissionResponseFailureText('allow', new Error('boom'))).toContain('允许')
    expect(permissionResponseFailureText('deny', new Error('boom'))).toContain('拒绝')
  })
})
