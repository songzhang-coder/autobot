import { describe, expect, it } from 'bun:test'
import { uploadErrorText } from './uploadErrorText'

describe('upload error text', () => {
  it('explains oversized attachments with an actionable Chinese hint', () => {
    const text = uploadErrorText(new Response('', { status: 413, statusText: 'Request Entity Too Large' }), null)
    expect(text).toContain('过大')
    expect(text).toContain('压缩')
  })

  it('maps raw server messages instead of leaking upload failed: status', () => {
    const text = uploadErrorText(new Response('', { status: 400 }), { message: 'http: request body too large' })
    expect(text).toContain('过大')
    expect(text).not.toContain('upload failed')
  })

  it('keeps a readable server message when it already tells the user what to do', () => {
    const text = uploadErrorText(new Response('', { status: 409 }), { message: '磁盘空间不足，请清理工作区后重试。' })
    expect(text).toBe('磁盘空间不足，请清理工作区后重试。')
  })

  it('keeps the count of already uploaded files in a batch', () => {
    const text = uploadErrorText(new Response('', { status: 500 }), {}, 2)
    expect(text).toContain('网关内部错误')
    expect(text).toContain('已成功上传 2 个')
  })
})
