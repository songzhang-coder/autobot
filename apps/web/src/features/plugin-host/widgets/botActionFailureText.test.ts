import { describe, expect, it } from 'bun:test'
import { botActionFailureText } from './botActionFailureText'

// P66-A：助手列表的暂停/恢复、删除、迁移工作区失败时，过去只拼接后端英文原文；
// 这里按动作与错误特征给出「失败原因 + 下一步」，并保留原始信息便于排查。
describe('botActionFailureText', () => {
  it('keeps the action-specific prefix', () => {
    expect(botActionFailureText('toggle', new Error('boom'))).toContain('更新助手状态失败')
    expect(botActionFailureText('delete', new Error('boom'))).toContain('删除助手失败')
    expect(botActionFailureText('migrate', new Error('boom'))).toContain('迁移助手工作区失败')
  })

  it('guides re-login and admin permission on auth failures', () => {
    const expired = botActionFailureText('delete', new Error('HTTP 401 unauthorized'))
    expect(expired).toContain('登录状态已失效')
    expect(expired).toContain('重新登录')
    const forbidden = botActionFailureText('migrate', new Error('HTTP 403 forbidden'))
    expect(forbidden).toContain('没有权限')
    expect(forbidden).toContain('管理员')
  })

  it('explains missing bot or workspace with a next step', () => {
    const missingBot = botActionFailureText('toggle', new Error('HTTP 404 bot not found'))
    expect(missingBot).toContain('助手不存在')
    expect(missingBot).toContain('刷新')
    const missingWorkspace = botActionFailureText('migrate', new Error('linux host unavailable'))
    expect(missingWorkspace).toContain('工作区')
    expect(missingWorkspace).toContain('重新选择')
  })

  it('gives conflict, busy and network guidance', () => {
    const conflict = botActionFailureText('delete', new Error('HTTP 409 conflict'))
    expect(conflict).toContain('冲突')
    expect(conflict).toContain('刷新')
    const busy = botActionFailureText('migrate', new Error('bot is busy'))
    expect(busy).toContain('正在运行')
    expect(busy).toContain('稍后')
    const offline = botActionFailureText('toggle', new Error('Failed to fetch'))
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('重试')
  })

  it('covers server errors and preserves the raw detail', () => {
    const server = botActionFailureText('migrate', new Error('HTTP 502 bad gateway'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('网关日志')
    const raw = botActionFailureText('delete', new Error('permission denied on keyring'))
    expect(raw).toContain('permission denied on keyring')
    expect(raw).toContain('权限')
    const empty = botActionFailureText('toggle', '')
    expect(empty).toContain('未知错误')
    expect(empty).toContain('重试')
  })
})
