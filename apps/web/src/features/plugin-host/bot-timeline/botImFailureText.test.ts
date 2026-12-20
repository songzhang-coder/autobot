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
