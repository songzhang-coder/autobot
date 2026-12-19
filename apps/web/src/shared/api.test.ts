import { describe, expect, it } from 'bun:test'
import { apiErrorMessage, parseApiEnvelope, userFacingError } from './api'

describe('shared api error messages', () => {
  it('maps known raw server error codes to actionable Chinese', () => {
    const res = new Response('', { status: 401, statusText: 'Unauthorized' })
    expect(apiErrorMessage(res, { error: true, message: 'unauthenticated' })).toContain('登录已过期')
    expect(apiErrorMessage(res, { error: true, message: 'unauthenticated' })).toContain('重新登录')
    expect(apiErrorMessage(res, { error: true, message: 'forbidden' })).toContain('没有权限')
    expect(apiErrorMessage(res, { error: true, message: 'session not found' })).toContain('会话不存在')
    expect(apiErrorMessage(res, { error: true, message: 'method not allowed' })).toContain('不支持')
    expect(apiErrorMessage(res, { error: true, message: 'invalid runtime token' })).toContain('重新生成安装命令')
  })

  it('keeps server-provided messages unchanged when already readable', () => {
    const res = new Response('', { status: 400 })
    expect(apiErrorMessage(res, { error: true, message: '请输入工作环境名称' })).toBe('请输入工作环境名称')
  })

  it('explains non-JSON gateway errors with status and retry guidance', () => {
    const res = new Response('<html>bad gateway</html>', { status: 502, statusText: 'Bad Gateway' })
    const text = apiErrorMessage(res, {})
    expect(text).toContain('网关暂时不可用')
    expect(text).toContain('502')
    expect(text).toContain('稍候重试')
    const notFound = apiErrorMessage(new Response('', { status: 404, statusText: 'Not Found' }), undefined)
    expect(notFound).toContain('404')
    expect(notFound).toContain('网关版本')
  })

  it('parseApiEnvelope throws the friendly message for raw errors', async () => {
    const res = new Response(JSON.stringify({ error: true, message: 'unauthenticated' }), { status: 401 })
    await expect(parseApiEnvelope(res)).rejects.toThrow('登录已过期')
  })

  it('userFacingError turns network failures into actionable guidance', () => {
    expect(userFacingError(new TypeError('Failed to fetch'))).toContain('无法连接网关')
    expect(userFacingError(new Error('Load failed'))).toContain('无法连接网关')
    expect(userFacingError(new Error('请输入工作环境名称'))).toBe('请输入工作环境名称')
    expect(userFacingError(undefined)).toContain('请稍后重试')
  })
})
