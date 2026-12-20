import { describe, expect, it } from 'bun:test'
import { avatarPickFailureText } from './avatarPickFailureText'

describe('avatarPickFailureText', () => {
  it('explains unsupported or corrupt images with a next step', () => {
    const unsupported = avatarPickFailureText(new Error('The source image could not be decoded.'))
    expect(unsupported).toContain('格式不受支持')
    expect(unsupported).toContain('JPG/PNG')
    expect(avatarPickFailureText(new Error('NotSupportedError: unsupported image'))).toContain('格式不受支持')
  })

  it('explains oversized and unprocessable images', () => {
    expect(avatarPickFailureText(new Error('图片太大，请换一张'))).toContain('过大')
    expect(avatarPickFailureText(new Error('无法处理图片'))).toContain('重试')
  })

  it('explains memory failures and keeps a fallback with the raw detail', () => {
    expect(avatarPickFailureText(new Error('QuotaExceededError'))).toContain('内存')
    expect(avatarPickFailureText('')).toContain('未知错误')
    const raw = avatarPickFailureText(new Error('boom detail'))
    expect(raw).toContain('boom detail')
    expect(raw).toContain('文字头像')
  })
})
