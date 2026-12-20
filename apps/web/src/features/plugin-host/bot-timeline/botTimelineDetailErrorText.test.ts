import { describe, expect, it } from 'bun:test'
import { botTimelineDetailErrorText } from './botTimelineDetailErrorText'

describe('botTimelineDetailErrorText', () => {
  it('explains auth, permission and gone cases with a next step', () => {
    expect(botTimelineDetailErrorText(new Error('401 unauthorized'))).toContain('重新登录')
    expect(botTimelineDetailErrorText(new Error('invalid token'))).toContain('重新登录')
    expect(botTimelineDetailErrorText(new Error('403 forbidden'))).toContain('权限')
    const gone = botTimelineDetailErrorText(new Error('404 not found'))
    expect(gone).toContain('刷新时间线')
    expect(gone).toContain('加载时间线条目详情失败')
  })

  it('explains rate limit, timeout, network and server failures', () => {
    expect(botTimelineDetailErrorText(new Error('429 too many requests'))).toContain('稍等')
    expect(botTimelineDetailErrorText(new Error('request timeout'))).toContain('请求超时')
    expect(botTimelineDetailErrorText(new Error('ECONNREFUSED'))).toContain('网络不可达')
    expect(botTimelineDetailErrorText(new Error('502 bad gateway'))).toContain('服务暂时不可用')
  })

  it('keeps a labeled fallback with the raw detail and a retry hint', () => {
    expect(botTimelineDetailErrorText('')).toContain('未知错误')
    const raw = botTimelineDetailErrorText(new Error('boom detail'))
    expect(raw).toContain('加载时间线条目详情失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('网关日志')
  })
})
