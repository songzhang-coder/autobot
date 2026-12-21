import { describe, expect, it } from 'bun:test'
import { botImFailureText } from './botImFailureText'

describe('botImFailureText', () => {
  it('separates history and media labels', () => {
    expect(botImFailureText('history', new Error('boom'))).toContain('历史消息')
    expect(botImFailureText('media', new Error('boom'))).toContain('附件')
  })

  it('guides auth and permission failures', () => {
    expect(botImFailureText('history', new Error('401 unauthorized'))).toContain('重新登录')
    expect(botImFailureText('media', new Error('403 forbidden'))).toContain('会话的权限')
  })

  it('explains missing session and removed attachment separately', () => {
    expect(botImFailureText('history', new Error('404 not found'))).toContain('会话可能已不存在')
    expect(botImFailureText('media', new Error('no such file'))).toContain('移动或删除')
  })

  it('explains network, timeout and server failures', () => {
    expect(botImFailureText('history', new Error('ECONNREFUSED'))).toContain('网络不可达')
    expect(botImFailureText('media', new Error('request timeout'))).toContain('请求超时')
    expect(botImFailureText('history', new Error('503 service unavailable'))).toContain('服务暂时不可用')
  })

  it('preserves the raw detail for unknown failures and empty errors', () => {
    expect(botImFailureText('history', '')).toContain('未知错误')
    expect(botImFailureText('media', new Error('decode failed'))).toContain('decode failed')
  })
})

// P79-A：兜底分支与限流也要给出下一步——过去兜底只剩原始错误，用户不知道能做什么；
// media（附件）与 history（历史消息）的可行动作不同（刷新会话 vs 返回列表重开）。
describe('botImFailureText 兜底与限流（P79）', () => {
  it('429/限流给出等待时长', () => {
    const text = botImFailureText('history', new Error('429 Too Many Requests'))
    expect(text).toContain('请求过于频繁')
    expect(text).toContain('重试')
  })
  it('附件兜底提示刷新会话后重试', () => {
    const text = botImFailureText('media', new Error('decode failed'))
    expect(text).toContain('刷新会话后重试')
    expect(text).toContain('decode failed')
  })
  it('历史消息兜底提示返回列表重新打开', () => {
    const text = botImFailureText('history', new Error('unknown thing'))
    expect(text).toContain('返回列表重新打开')
    expect(text).toContain('unknown thing')
  })
  it('空错误也带可行动作', () => {
    expect(botImFailureText('media', '')).toContain('刷新会话后重试')
    expect(botImFailureText('history', '')).toContain('返回列表重新打开')
  })
})

// P84-A：向上翻更早的 IM 消息失败过去被静默吞掉（catch 后直接 return false），
// 用户滚到顶部没有任何提示也不知道能重试。新增 older 口径给出「更早消息」原因与重试指引。
describe('botImFailureText 翻更早消息(older)（P84）', () => {
  it('older 口径给出更早消息标签与重试下一步', () => {
    const text = botImFailureText('older', new Error('boom'))
    expect(text).toContain('更早消息')
    expect(text).toContain('重试')
  })

  it('older 口径对登录过期、限流、网络错误分别给出对应指引', () => {
    const auth = botImFailureText('older', new Error('401 unauthorized'))
    expect(auth).toContain('重新登录')
    const rate = botImFailureText('older', new Error('429 too many requests'))
    expect(rate).toContain('请求过于频繁')
    expect(rate).toContain('重试')
    const net = botImFailureText('older', new Error('Failed to fetch'))
    expect(net).toContain('网络不可达')
  })

  it('older 口径空错误也有可行动作', () => {
    const text = botImFailureText('older', '')
    expect(text).toContain('未知错误')
    expect(text).toContain('重试')
  })
})
