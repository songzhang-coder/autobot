import { describe, expect, it } from 'bun:test'
import { sessionArchiveError } from './sessionArchiveError'

/**
 * P47-A：会话归档/恢复失败提示。
 * 过去直接拼 `res.statusText || res.status`，用户只看到
 * `归档会话失败: Internal Server Error` 或 `恢复会话失败: 404`。
 */
describe('session archive error', () => {
  it('translates HTTP 500 status text into actionable Chinese', () => {
    const text = sessionArchiveError(
      '归档会话',
      new Response('', { status: 500, statusText: 'Internal Server Error' }),
      null,
    )
    expect(text).toContain('归档会话失败')
    expect(text).toContain('网关内部错误')
    expect(text).not.toContain('Internal Server Error')
  })

  it('keeps a readable server message when it already tells the user what to do', () => {
    const text = sessionArchiveError(
      '归档会话',
      new Response('', { status: 409 }),
      { message: '会话正在运行，请结束后再归档。' },
    )
    expect(text).toBe('归档会话失败：会话正在运行，请结束后再归档。')
  })

  it('explains 403 on restore with next steps', () => {
    const text = sessionArchiveError('恢复会话', new Response('', { status: 403 }), {})
    expect(text).toContain('恢复会话失败')
    expect(text).toContain('没有权限')
    expect(text).toContain('联系管理员')
  })

  it('explains 404 as a gateway/page version mismatch', () => {
    const text = sessionArchiveError('恢复会话', new Response('', { status: 404 }), null)
    expect(text).toContain('接口或资源不存在')
    expect(text).toContain('版本一致')
  })
})
