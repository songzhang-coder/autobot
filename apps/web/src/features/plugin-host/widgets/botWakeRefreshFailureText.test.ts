import { describe, expect, test } from 'bun:test'
import { botWakeRefreshFailureText } from './botWakeRefreshFailureText'

describe('botWakeRefreshFailureText（P81）', () => {
  test('登录过期与权限不足给出重新登录或确认归属的下一步', () => {
    expect(botWakeRefreshFailureText(new Error('HTTP 401 unauthorized'))).toContain('重新登录')
    expect(botWakeRefreshFailureText(new Error('invalid token'))).toContain('重新登录')
    const forbidden = botWakeRefreshFailureText(new Error('HTTP 403 forbidden'))
    expect(forbidden).toContain('权限')
    expect(forbidden).toContain('归属')
  })

  test('助手不存在时提示刷新助手列表', () => {
    const text = botWakeRefreshFailureText(new Error('HTTP 404 bot not found'))
    expect(text).toContain('助手')
    expect(text).toContain('刷新')
  })

  test('网络与超时失败指向网关与网络', () => {
    expect(botWakeRefreshFailureText(new Error('Failed to fetch'))).toContain('网关')
    expect(botWakeRefreshFailureText(new Error('request timeout'))).toContain('超时')
  })

  test('服务端错误与未知兜底保留原始信息并可排查', () => {
    expect(botWakeRefreshFailureText(new Error('HTTP 502 bad gateway'))).toContain('暂时不可用')
    const raw = botWakeRefreshFailureText(new Error('boom-detail-42'))
    expect(raw).toContain('刷新唤醒信息失败')
    expect(raw).toContain('boom-detail-42')
    expect(botWakeRefreshFailureText('')).toContain('未知错误')
  })
})
