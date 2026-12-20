import { describe, expect, it } from 'bun:test'
import { feedbackFailureText } from './feedbackFailureText'

describe('feedbackFailureText', () => {
  const cases: { action: 'submit' | 'list'; raw: string; want: string[] }[] = [
        { action: 'submit', raw: 'HTTP 401', want: ['登录状态已失效', '重新登录', '标题和正文会保留'] },
    { action: 'submit', raw: 'HTTP 403', want: ['没有提交反馈的权限', '管理员'] },
    { action: 'list', raw: 'HTTP 403', want: ['没有查看反馈记录的权限', '管理员'] },
    { action: 'submit', raw: 'HTTP 404', want: ['网关不提供反馈接口', '升级'] },
    { action: 'submit', raw: 'HTTP 429', want: ['提交过于频繁', '稍等'] },
    { action: 'submit', raw: 'HTTP 400', want: ['标题或正文不符合要求', '精简'] },
    { action: 'submit', raw: 'title is required', want: ['标题或正文不符合要求', '精简'] },
    { action: 'submit', raw: 'HTTP 502', want: ['反馈服务暂时不可用', '网关日志'] },
    { action: 'list', raw: 'failed to fetch', want: ['无法连接网关', '网络'] },
    { action: 'list', raw: 'timeout', want: ['无法连接网关', '网络'] },
  ]

  it('maps submit/list failures to Chinese cause plus next step', () => {
    for (const c of cases) {
      const text = feedbackFailureText(c.action, new Error(c.raw))
      for (const want of c.want) expect(text).toContain(want)
    }
  })

  it('keeps the action name and original reason for unknown errors', () => {
    const submitText = feedbackFailureText('submit', new Error('boom'))
    expect(submitText).toContain('提交失败')
    expect(submitText).toContain('boom')
    expect(submitText).toContain('重试')

    const listText = feedbackFailureText('list', 'plain-string')
    expect(listText).toContain('最近提交加载失败')
    expect(listText).toContain('plain-string')
  })

  it('tolerates empty and non-error values', () => {
    expect(feedbackFailureText('submit', undefined)).toContain('提交失败')
    expect(feedbackFailureText('submit', '')).toContain('未知错误')
    expect(feedbackFailureText('submit', null)).toContain('提交失败')
    expect(feedbackFailureText('list', { code: 500 })).toContain('最近提交加载失败')
  })

  it('distinguishes submit from list wording for the same status code', () => {
    const submitText = feedbackFailureText('submit', new Error('HTTP 401'))
    const listText = feedbackFailureText('list', new Error('HTTP 401'))
    expect(submitText).not.toBe(listText)
    expect(submitText.startsWith('提交失败')).toBe(true)
    expect(listText.startsWith('最近提交加载失败')).toBe(true)
  })

  it('never returns an empty hint', () => {
    for (const action of ['submit', 'list'] as const) {
      for (const raw of ['', 'x', 'HTTP 500', new Error('')]) {
        expect(feedbackFailureText(action, raw).trim().length).toBeGreaterThan(8)
      }
    }
  })
})
