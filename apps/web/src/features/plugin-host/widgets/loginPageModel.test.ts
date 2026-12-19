import { describe, expect, it } from 'bun:test'
import { loginMethodsHint } from './loginPageModel'

// P38-A：首次登录页在「未配置任何登录方式」时只说一句现状，新用户不知道下一步。
// 这里把登录方式提示抽成纯函数，并补上可操作的配置指引（本地开发 / Google / 企业 SSO）。
describe('login page method hint', () => {
  it('lists the configured enterprise providers', () => {
    expect(loginMethodsHint({ sso: true, google: true, local: false })).toBe(
      '使用 企业 SSO 或 Google 账号登录',
    )
    expect(loginMethodsHint({ sso: true, google: false, local: false })).toBe('使用 企业 SSO 账号登录')
  })

  it('explains local development login when it is enabled', () => {
    expect(loginMethodsHint({ sso: false, google: false, local: true })).toContain('WS_LOCAL_LOGIN=1')
  })

  it('tells the user how to enable a login method when nothing is configured', () => {
    const text = loginMethodsHint({ sso: false, google: false, local: false })
    expect(text).toContain('未配置')
    expect(text).toContain('WS_LOCAL_LOGIN=1')
    expect(text).toContain('GOOGLE_CLIENT')
    expect(text).toContain('企业 SSO')
  })
})
