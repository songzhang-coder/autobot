import { describe, expect, test } from 'bun:test'
import { botRailOlderErrorText } from './botRailOlderErrorText'

describe('botRailOlderErrorText（P81）', () => {
  test('登录过期与权限不足给出下一步', () => {
    expect(botRailOlderErrorText(new Error('HTTP 401 unauthorized'))).toContain('重新登录')
    expect(botRailOlderErrorText(new Error('HTTP 403 forbidden'))).toContain('权限')
  })

  test('会话不存在时提示重新选择会话', () => {
    expect(botRailOlderErrorText(new Error('HTTP 404 not found'))).toContain('重新选择会话')
  })

  test('网络与超时失败指向网络', () => {
    expect(botRailOlderErrorText(new Error('Failed to fetch'))).toContain('网络')
    expect(botRailOlderErrorText(new Error('request timeout'))).toContain('超时')
  })

  test('限流与服务端错误给出稍后重试，未知兜底保留原文', () => {
    expect(botRailOlderErrorText(new Error('HTTP 429 too many requests'))).toContain('稍等')
    expect(botRailOlderErrorText(new Error('HTTP 503 service unavailable'))).toContain('稍后重试')
    const raw = botRailOlderErrorText(new Error('older-detail-7'))
    expect(raw).toContain('加载更早的岗位记录失败')
    expect(raw).toContain('older-detail-7')
  })
})
