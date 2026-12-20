import { describe, expect, it } from 'bun:test'
import { mergeRequestActionFailureText } from './mergeRequestActionFailureText'

describe('mergeRequestActionFailureText', () => {
  const cases: { action: 'merge' | 'close'; raw: string; want: string[] }[] = [
    { action: 'merge', raw: 'HTTP 401', want: ['登录状态已失效', '重新登录'] },
    { action: 'merge', raw: 'HTTP 403', want: ['没有合并权限', '维护者'] },
    { action: 'close', raw: 'HTTP 403', want: ['没有关闭', '提交人'] },
    { action: 'merge', raw: 'HTTP 404', want: ['已被合并、关闭或删除', '刷新列表'] },
    { action: 'merge', raw: 'HTTP 405', want: ['冲突', '提交人'] },
    { action: 'merge', raw: 'merge conflict', want: ['冲突', '提交人'] },
    { action: 'merge', raw: 'failed to fetch', want: ['无法连接插件群组服务', '重试'] },
    { action: 'close', raw: 'HTTP 502', want: ['暂时不可用', '稍后重试'] },
  ]

  it('maps merge/close failures to Chinese cause plus next step', () => {
    for (const c of cases) {
      const text = mergeRequestActionFailureText(c.action, new Error(c.raw))
      expect(text).toContain(c.want[0])
      expect(text).toContain(c.want[1])
    }
  })

  it('keeps the action name and original reason for unknown errors', () => {
    const mergeText = mergeRequestActionFailureText('merge', new Error('boom'))
    expect(mergeText).toContain('合并失败')
    expect(mergeText).toContain('boom')
    expect(mergeText).toContain('重试')

    const closeText = mergeRequestActionFailureText('close', new Error('boom'))
    expect(closeText).toContain('关闭失败')
  })

  it('handles empty error values without printing undefined', () => {
    const text = mergeRequestActionFailureText('merge', '')
    expect(text).toContain('合并失败')
    expect(text).toContain('未知错误')
    expect(text).not.toContain('undefined')
  })
})
