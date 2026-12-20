import { describe, expect, it } from 'bun:test'
import { helpDocsErrorText } from './helpDocsErrorText'

// P62-A2：帮助页签拉「已装插件用法」失败时只有原文错误、无重试；用户不知道平台文档其实还在。
// 这里要求：中文原因 + 下一步 + 明确「平台文档仍可查看」。
describe('helpDocsErrorText', () => {
  it('says platform docs are still available and points at gateway upgrade on 404', () => {
    const text = helpDocsErrorText(new Error('接口或资源不存在（HTTP 404），请确认网关版本与页面版本一致。'))
    expect(text).toContain('插件用法')
    expect(text).toContain('平台文档')
    expect(text).toContain('重试')
  })

  it('asks for re-login or admin permission on auth failures', () => {
    for (const raw of ['登录已过期或未登录，请重新登录后重试。', '当前账号没有权限执行该操作，请确认登录账号或联系管理员。']) {
      const text = helpDocsErrorText(new Error(raw))
      expect(text).toContain('插件用法')
      expect(text).toContain('平台文档')
      expect(text).toContain('重试')
    }
  })

  it('handles offline, throttled and 5xx gateways', () => {
    expect(helpDocsErrorText(new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(helpDocsErrorText(new Error('请求过于频繁（HTTP 429），请稍候再试。'))).toContain('过于频繁')
    const unavailable = helpDocsErrorText(new Error('网关暂时不可用（HTTP 502），可能正在重启或后端尚未就绪，请稍候重试。'))
    expect(unavailable).toContain('网关')
    expect(unavailable).toContain('重试')
  })

  it('keeps the raw detail in the fallback and never returns an empty message', () => {
    const detail = helpDocsErrorText(new Error('markdown 解析失败'))
    expect(detail).toContain('markdown 解析失败')
    expect(detail).toContain('平台文档')
    const empty = helpDocsErrorText(undefined)
    expect(empty).toContain('插件用法')
    expect(empty).toContain('平台文档')
  })
})
