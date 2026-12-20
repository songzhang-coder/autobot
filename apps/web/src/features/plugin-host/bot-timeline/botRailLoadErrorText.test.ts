import { describe, expect, it } from 'bun:test'
import { botRailLoadErrorText } from './botRailLoadErrorText'

describe('botRailLoadErrorText', () => {
  it('explains auth and permission failures with a next step', () => {
    expect(botRailLoadErrorText(new Error('401 unauthorized'))).toContain('重新登录')
    expect(botRailLoadErrorText(new Error('invalid token'))).toContain('重新登录')
    expect(botRailLoadErrorText(new Error('403 forbidden'))).toContain('权限')
  })

  it('explains gone session, rate limit, timeout, network and server failures', () => {
    expect(botRailLoadErrorText(new Error('404 not found'))).toContain('会话')
    expect(botRailLoadErrorText(new Error('429 too many requests'))).toContain('稍等')
    expect(botRailLoadErrorText(new Error('request timeout'))).toContain('超时')
    expect(botRailLoadErrorText(new Error('Failed to fetch'))).toContain('网络')
    expect(botRailLoadErrorText(new Error('502 bad gateway'))).toContain('服务暂时不可用')
  })

  it('keeps a labeled fallback with the raw detail and a retry hint', () => {
    expect(botRailLoadErrorText('')).toContain('未知错误')
    const raw = botRailLoadErrorText(new Error('boom detail'))
    expect(raw).toContain('加载岗位时间线失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('重试')
  })
})
