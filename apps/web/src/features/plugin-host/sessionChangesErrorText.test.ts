import { describe, expect, it } from 'bun:test'
import { sessionChangesErrorText } from './sessionChangesErrorText'

// P62-A1：变更页签失败时只有原文错误、还同时显示「没有改动」空态，用户无法判断是没改动还是没加载出来。
// 这里要求：中文原因 + 下一步 + 指向「重试」，并保留原始细节兜底。
describe('sessionChangesErrorText', () => {
  it('explains a missing session/endpoint and tells the user to retry or refresh', () => {
    const text = sessionChangesErrorText(new Error('接口或资源不存在（HTTP 404），请确认网关版本与页面版本一致。'))
    expect(text).toContain('加载会话变更失败')
    expect(text).toContain('不存在')
    expect(text).toContain('重试')
  })

  it('asks for re-login or an admin account on auth failures', () => {
    for (const raw of ['登录已过期或未登录，请重新登录后重试。', '当前账号没有权限执行该操作，请确认登录账号或联系管理员。']) {
      const text = sessionChangesErrorText(new Error(raw))
      expect(text).toContain('加载会话变更失败')
      expect(text).toContain('重试')
      expect(text.length).toBeGreaterThan(raw.length)
    }
  })

  it('points at network and gateway availability when unreachable or 5xx', () => {
    const offline = sessionChangesErrorText(new Error('Failed to fetch'))
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('重试')
    const unavailable = sessionChangesErrorText(new Error('网关暂时不可用（HTTP 503），可能正在重启或后端尚未就绪，请稍候重试。'))
    expect(unavailable).toContain('网关')
    expect(unavailable).toContain('重试')
  })

  it('keeps the raw detail in the fallback and never returns an empty message', () => {
    const detail = sessionChangesErrorText(new Error('diff 解析失败'))
    expect(detail).toContain('diff 解析失败')
    expect(detail).toContain('重试')
    const empty = sessionChangesErrorText(undefined)
    expect(empty).toContain('加载会话变更失败')
    expect(empty).toContain('重试')
  })
})
