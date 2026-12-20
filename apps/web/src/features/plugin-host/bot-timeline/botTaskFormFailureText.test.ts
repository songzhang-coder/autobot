import { describe, expect, it } from 'bun:test'
import { botTaskFormFailureText } from './botTaskFormFailureText'

describe('botTaskFormFailureText', () => {
  it('guides login expiry, permission and missing session', () => {
    expect(botTaskFormFailureText(new Error('401 unauthorized'))).toContain('重新登录')
    expect(botTaskFormFailureText(new Error('403 forbidden'))).toContain('权限')
    const missing = botTaskFormFailureText(new Error('session not found'))
    expect(missing).toContain('重新打开会话')
    expect(missing).toContain('提交回答失败')
  })

  it('explains stale question, rate limit, timeout, network and server failures', () => {
    const stale = botTaskFormFailureText(new Error('409 already answered'))
    expect(stale).toContain('已被回答')
    expect(botTaskFormFailureText(new Error('429 too many requests'))).toContain('稍等')
    expect(botTaskFormFailureText(new Error('request timeout'))).toContain('请求超时')
    expect(botTaskFormFailureText(new Error('Failed to fetch'))).toContain('网络不可达')
    expect(botTaskFormFailureText(new Error('500 internal server error'))).toContain('服务暂时不可用')
  })

  it('keeps a labeled fallback that points at 提交/跳过', () => {
    expect(botTaskFormFailureText('')).toContain('未知错误')
    const raw = botTaskFormFailureText(new Error('boom detail'))
    expect(raw).toContain('提交回答失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('跳过')
  })
})
