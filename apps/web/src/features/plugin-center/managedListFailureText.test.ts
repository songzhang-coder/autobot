import { describe, expect, it } from 'bun:test'
import { managedListFailureText } from './managedListFailureText'

// P64-A：插件设置里 managed-list 集合编辑器（加载/保存/删除）过去直接展示后端原文，
// 这里按动作与错误特征补中文原因 + 下一步，并保留原始信息。
describe('managedListFailureText', () => {
  it('keeps the action-specific prefix', () => {
    expect(managedListFailureText('load', new Error('boom'))).toContain('加载条目失败')
    expect(managedListFailureText('save', new Error('boom'))).toContain('保存条目失败')
    expect(managedListFailureText('delete', new Error('boom'))).toContain('删除条目失败')
  })

  it('asks for re-login or admin permission on auth failures', () => {
    const expired = managedListFailureText('load', new Error('HTTP 401 unauthorized'))
    expect(expired).toContain('登录状态已失效')
    expect(expired).toContain('重新登录')
    const forbidden = managedListFailureText('save', new Error('HTTP 403 forbidden'))
    expect(forbidden).toContain('没有权限')
    expect(forbidden).toContain('管理员')
  })

  it('points at gateway upgrade when the collection API is missing', () => {
    const text = managedListFailureText('save', new Error('HTTP 404 not found'))
    expect(text).toContain('网关')
    expect(text).toContain('升级')
  })

  it('explains conflict and throttling with a next step', () => {
    const conflict = managedListFailureText('save', new Error('HTTP 409 conflict'))
    expect(conflict).toContain('冲突')
    expect(conflict).toContain('刷新')
    const throttled = managedListFailureText('delete', new Error('HTTP 429 too many requests'))
    expect(throttled).toContain('过于频繁')
    expect(throttled).toContain('重试')
  })

  it('gives retry guidance for network and server errors', () => {
    const offline = managedListFailureText('load', new Error('Failed to fetch'))
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('重试')
    const server = managedListFailureText('save', new Error('HTTP 502 bad gateway'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('网关日志')
  })

  it('preserves the raw detail and never drops the failure', () => {
    const text = managedListFailureText('delete', new Error('permission denied on keyring'))
    expect(text).toContain('permission denied on keyring')
    expect(text).toContain('权限')
    const empty = managedListFailureText('load', '')
    expect(empty).toContain('未知错误')
    expect(empty).toContain('重试')
  })
})
