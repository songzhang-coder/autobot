import { describe, expect, it } from 'bun:test'
import { contextUsageFailureText } from './contextUsageFailureText'

// P65-A：Context Usage 面板过去把后端原始错误直接展示给用户（`String(err)`），
// 这里按失败类型补中文原因与下一步，同时保留原始信息便于排查。
describe('contextUsageFailureText', () => {
  it('asks for re-login on auth failures', () => {
    const text = contextUsageFailureText(new Error('HTTP 401 unauthorized'))
    expect(text).toContain('登录状态已失效')
    expect(text).toContain('重新登录')
  })

  it('explains permission and missing-session errors', () => {
    expect(contextUsageFailureText(new Error('HTTP 403 forbidden'))).toContain('没有权限')
    const missing = contextUsageFailureText(new Error('HTTP 404 session not found'))
    expect(missing).toContain('会话')
    expect(missing).toContain('重新打开')
  })

  it('gives retry guidance for network and server failures', () => {
    expect(contextUsageFailureText(new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(contextUsageFailureText(new Error('HTTP 503 service unavailable'))).toContain('稍后重试')
  })

  it('preserves the raw detail and falls back safely', () => {
    const text = contextUsageFailureText(new Error('unexpected decoder state'))
    expect(text).toContain('unexpected decoder state')
    expect(text).toContain('重试')
    expect(contextUsageFailureText('')).toContain('未知错误')
  })
})
