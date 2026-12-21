import { describe, expect, it } from 'bun:test'
import { loginProvidersFailureText } from './loginProvidersFailure'

// P73-A：登录页「登录方式列表」请求失败时，过去静默按空数组处理，
// 页面会误报「当前未配置任何登录方式」，把网络/网关故障误导成配置问题。
// 这里把失败原因翻成中文并给出下一步；只有确认为空才提示去配置。
describe('login providers failure text', () => {
  it('explains browser network failures in Chinese', () => {
    const text = loginProvidersFailureText('Failed to fetch')
    expect(text).toContain('无法连接')
    expect(text).toContain('刷新')
  })

  it('keeps gateway messages but appends a next step', () => {
    const text = loginProvidersFailureText('服务器错误，请稍后重试。')
    expect(text).toContain('服务器错误')
    expect(text).toContain('刷新')
  })

  it('explains timeouts and offline gateways', () => {
    expect(loginProvidersFailureText('请求超时')).toContain('超时')
    expect(loginProvidersFailureText('ECONNREFUSED')).toContain('无法连接')
  })

  it('returns empty text when the request succeeded', () => {
    expect(loginProvidersFailureText('')).toBe('')
    expect(loginProvidersFailureText('   ')).toBe('')
  })

  it('points at the providers endpoint for admins instead of telling users to configure login', () => {
    const text = loginProvidersFailureText('Failed to fetch')
    expect(text).not.toContain('未配置任何登录方式')
    expect(text).toContain('/api/auth/providers')
  })
})
