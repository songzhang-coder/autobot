import { describe, expect, it } from 'bun:test'
import { hostWorkspaceAddFailureText } from './hostWorkspaceAddFailureText'

// P64-A：助手设置「工作环境」里添加本机 / 添加云桌面失败过去直接展示后端原文，
// 这里按添加类型与错误特征补中文原因 + 下一步。
describe('hostWorkspaceAddFailureText', () => {
  it('keeps the add-kind prefix', () => {
    expect(hostWorkspaceAddFailureText('local', new Error('boom'))).toContain('添加本机失败')
    expect(hostWorkspaceAddFailureText('cloud', new Error('boom'))).toContain('添加云桌面失败')
  })

  it('asks for re-login or admin permission on auth failures', () => {
    const expired = hostWorkspaceAddFailureText('cloud', new Error('HTTP 401 unauthorized'))
    expect(expired).toContain('登录状态已失效')
    expect(expired).toContain('重新登录')
    const forbidden = hostWorkspaceAddFailureText('local', new Error('HTTP 403 forbidden'))
    expect(forbidden).toContain('没有权限')
    expect(forbidden).toContain('管理员')
  })

  it('suggests gateway upgrade when the endpoint is missing', () => {
    const text = hostWorkspaceAddFailureText('cloud', new Error('HTTP 404 not found'))
    expect(text).toContain('网关')
    expect(text).toContain('升级')
  })

  it('gives retry guidance for network, timeout and server errors', () => {
    const offline = hostWorkspaceAddFailureText('local', new Error('Failed to fetch'))
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('重试')
    const timeout = hostWorkspaceAddFailureText('cloud', new Error('request timed out'))
    expect(timeout).toContain('超时')
    const server = hostWorkspaceAddFailureText('cloud', new Error('HTTP 502 bad gateway'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('网关日志')
  })

  it('explains permission errors and keeps raw detail', () => {
    const text = hostWorkspaceAddFailureText('local', new Error('operation not permitted: runtime dir'))
    expect(text).toContain('权限')
    expect(text).toContain('operation not permitted: runtime dir')
    const empty = hostWorkspaceAddFailureText('cloud', '')
    expect(empty).toContain('未知错误')
  })
})
