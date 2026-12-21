import { describe, expect, test } from 'bun:test'
import { hostChannelActionFailureText } from './webHostRuntimeFailureText'

describe('hostChannelActionFailureText（P80）', () => {
  test('权限应答回传失败说明工具仍在等待并给出重试动作', () => {
    const text = hostChannelActionFailureText('permission', new Error('WebSocket is not open'))
    expect(text).toContain('回传权限应答失败')
    expect(text).toContain('会话通道尚未连接')
    expect(text).toContain('WebSocket is not open')
    expect(text).toContain('允许 / 拒绝')
    expect(text).toContain('网关日志')
  })

  test('连接与发送的网络失败指向网关与网络', () => {
    const connect = hostChannelActionFailureText('connect', new Error('Failed to fetch'))
    expect(connect).toContain('连接会话通道失败')
    expect(connect).toContain('无法连接网关')
    expect(connect).toContain('自动重连')
    const send = hostChannelActionFailureText('send', new Error('ECONNRESET'))
    expect(send).toContain('发送消息失败')
    expect(send).toContain('无法连接网关')
    expect(send).toContain('重试')
  })

  test('登录过期与权限不足给出重新登录或确认归属的下一步', () => {
    expect(hostChannelActionFailureText('send', new Error('HTTP 401 Unauthorized'))).toContain('重新登录')
    expect(hostChannelActionFailureText('permission', 'HTTP 403 Forbidden')).toContain('没有权限')
  })

  test('空错误、序列化错误与未知原文都保留可排查信息', () => {
    const empty = hostChannelActionFailureText('connect', '')
    expect(empty).toContain('未知错误')
    expect(empty).toContain('网关进程')
    const json = hostChannelActionFailureText('send', new TypeError('Converting circular structure to JSON'))
    expect(json).toContain('无法序列化')
    expect(json).toContain('刷新页面')
    const unknown = hostChannelActionFailureText('permission', new Error('boom'))
    expect(unknown).toContain('boom')
    expect(unknown).toContain('重新点')
  })
})
