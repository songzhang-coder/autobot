import { describe, expect, test } from 'bun:test'
import { dirPickerFailureText } from './dirPickerFailureText'

describe('dirPickerFailureText', () => {
  test('turns directory listing HTTP/network failures into actionable Chinese', () => {
    const auth = dirPickerFailureText('list', new Error('HTTP 401 Unauthorized'))
    expect(auth).toContain('登录状态已失效')
    expect(auth).toContain('重新登录')

    const missing = dirPickerFailureText('list', new Error('HTTP 404'))
    expect(missing).toContain('目录不存在')
    expect(missing).toContain('上一级')

    const offline = dirPickerFailureText('list', new TypeError('Failed to fetch'))
    expect(offline).toContain('无法连接')
    expect(offline).toContain('重试')

    const server = dirPickerFailureText('list', new Error('HTTP 500 Internal Server Error'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('网关日志')
  })

  test('explains folder creation conflicts and keeps raw detail as fallback', () => {
    const conflict = dirPickerFailureText('mkdir', new Error('HTTP 409 Conflict'))
    expect(conflict).toContain('创建文件夹失败')
    expect(conflict).toContain('同名文件夹已存在')
    expect(conflict).toContain('换一个名称')

    const raw = dirPickerFailureText('mkdir', new Error('boom detail'))
    expect(raw).toContain('boom detail')
    expect(raw).toContain('重试')
    expect(dirPickerFailureText('list', '')).toContain('未知错误')
  })
})
