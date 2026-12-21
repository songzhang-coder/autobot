import { describe, expect, test } from 'bun:test'
import { composerUploadFailureText } from './composerUploadFailureText'

describe('composerUploadFailureText（P91）', () => {
  test('上传成功但没有工作区路径时给出中文原因与重试建议', () => {
    const text = composerUploadFailureText(new Error('upload returned empty path'))
    expect(text).toContain('工作区路径')
    expect(text).toContain('重新发送')
    expect(text).not.toContain('upload returned empty path')
  })

  test('空错误也不渲染 undefined', () => {
    const text = composerUploadFailureText('')
    expect(text).toContain('附件上传失败')
    expect(text).not.toContain('undefined')
  })

  test('断网时提示检查网关与网络', () => {
    expect(composerUploadFailureText(new Error('TypeError: Failed to fetch'))).toContain('无法连接网关')
  })

  test('磁盘或配额不足时提示清理文件', () => {
    expect(composerUploadFailureText(new Error('QuotaExceededError: storage full'))).toContain('存储空间不足')
  })

  test('登录失效与无权限分别给出下一步', () => {
    expect(composerUploadFailureText(new Error('401 Unauthorized'))).toContain('重新登录')
    expect(composerUploadFailureText(new Error('403 Forbidden'))).toContain('上传权限')
  })

  test('超过大小限制时提示压缩或拆分', () => {
    expect(composerUploadFailureText(new Error('413 Payload Too Large'))).toContain('上传大小限制')
  })

  test('未知错误保留原文并给下一步', () => {
    const text = composerUploadFailureText(new Error('boom 500'))
    expect(text).toContain('boom 500')
    expect(text).toContain('查看网关日志')
  })
})
