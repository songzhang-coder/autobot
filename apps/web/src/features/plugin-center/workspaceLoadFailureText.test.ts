import { describe, expect, it } from 'bun:test'
import { workspaceLoadFailureText } from './workspaceLoadFailureText'

// P63-A：工作环境列表加载失败过去只显示后端原文且没有恢复入口；
// 这里要求中文原因 + 下一步，并配合面板里的「重试加载」按钮。
describe('workspaceLoadFailureText', () => {
  it('asks for re-login or admin permission on auth failures', () => {
    const expired = workspaceLoadFailureText(new Error('HTTP 401 unauthorized'))
    expect(expired).toContain('登录状态已失效')
    expect(expired).toContain('重新登录')
    expect(expired).toContain('重试')
    const forbidden = workspaceLoadFailureText(new Error('HTTP 403 forbidden'))
    expect(forbidden).toContain('没有权限')
    expect(forbidden).toContain('管理员')
  })

  it('points at gateway upgrade when the workspace API is missing', () => {
    for (const raw of ['HTTP 404', 'workspace list not found']) {
      const text = workspaceLoadFailureText(new Error(raw))
      expect(text).toContain('缺少工作环境接口')
      expect(text).toContain('升级')
      expect(text).toContain('重试')
    }
  })

  it('explains network and gateway failures with the next step', () => {
    const offline = workspaceLoadFailureText(new Error('Failed to fetch'))
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('网络可达')
    expect(offline).toContain('重试')
    const server = workspaceLoadFailureText(new Error('HTTP 503 service unavailable'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('网关日志')
    expect(server).toContain('重试')
  })

  it('keeps the raw detail and a safe retry fallback', () => {
    const text = workspaceLoadFailureText(new Error('bad workspace payload'))
    expect(text).toContain('加载工作环境失败')
    expect(text).toContain('bad workspace payload')
    expect(text).toContain('重试')
    const empty = workspaceLoadFailureText(null)
    expect(empty).toContain('未知错误')
    expect(empty).toContain('重试')
  })
})
