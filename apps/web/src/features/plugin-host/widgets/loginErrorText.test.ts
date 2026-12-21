import { describe, expect, it } from 'bun:test'
import { loginErrorText } from './loginErrorText'

describe('loginErrorText', () => {
  it('explains cancelled authorization and expired login state', () => {
    expect(loginErrorText('Google 登录已取消')).toContain('取消')
    expect(loginErrorText('access_denied')).toContain('授权')
    expect(loginErrorText('登录状态已过期，请重试')).toContain('重新')
    expect(loginErrorText('invalid state')).toContain('过期')
  })

  it('explains service-side token failures and network failures', () => {
    expect(loginErrorText('Google 换票失败')).toContain('登录服务')
    expect(loginErrorText('oidc token exchange failed')).toContain('登录服务')
    expect(loginErrorText('oidc subject missing')).toContain('管理员')
    expect(loginErrorText('Failed to fetch')).toContain('网络')
    expect(loginErrorText(new Error('request timeout'))).toContain('超时')
  })

  it('keeps a labeled fallback with the raw detail and an empty input stays empty', () => {
    expect(loginErrorText('')).toBe('')
    const raw = loginErrorText('boom detail')
    expect(raw).toContain('登录失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('重试')
    expect(loginErrorText('企业 SSO 未返回授权码')).toContain('登录失败')
  })
})
