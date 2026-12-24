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
    expect(apiErrorMessage(res, { error: true, message: 'http: request body too large' })).toContain('压缩')
    const tooLarge = apiErrorMessage(new Response('', { status: 413, statusText: 'Request Entity Too Large' }), {})
    expect(tooLarge).toContain('413')
    expect(tooLarge).toContain('压缩')
  })

    // P38-A：这些后端原文会直接打到用户脸上（发消息、添加本机、插件动作），
  // 原文是英文且没告诉用户下一步，需要映射成可操作的中文提示。
  it('maps execution-end and workspace backend errors to next-step guidance', () => {
    const res = new Response('', { status: 409 })
    const notAttached = apiErrorMessage(res, { error: true, message: 'session is not attached' })
    expect(notAttached).toContain('执行端')
    expect(notAttached).toContain('添加本机')
    const hostUnavailable = apiErrorMessage(res, { error: true, message: 'linux host unavailable' })
    expect(hostUnavailable).toContain('工作环境')
    expect(hostUnavailable).toContain('在线')
    const pluginRuntime = apiErrorMessage(res, {
      error: true,
      message: 'plugin action runtime is not configured',
    })
    expect(pluginRuntime).toContain('插件')
    expect(pluginRuntime).toContain('启用')
    const invalidToken = apiErrorMessage(res, { error: true, message: 'invalid token' })
    expect(invalidToken).toContain('登录')
  })

    // P98-A：「添加本机 / 添加 SSH 主机」等 /api/runtime/devices* 接口实际会回这些英文原文，
  // 之前未命中映射会原样显示给用户（如「添加本机失败：unauthorized」「…runtime manager is required」）。
  it('maps runtime device endpoint raw errors to Chinese next steps', () => {
    const unauthorized = apiErrorMessage(new Response('', { status: 401 }), {
      error: true,
      message: 'unauthorized',
    })
    expect(unauthorized).toContain('登录')
    expect(unauthorized).not.toContain('unauthorized')
    const manager = apiErrorMessage(new Response('', { status: 500 }), {
      error: true,
      message: 'runtime manager is required',
    })
    expect(manager).toContain('工作环境')
    expect(manager).toContain('网关')
    expect(manager).not.toContain('runtime manager is required')
    const store = apiErrorMessage(new Response('', { status: 500 }), {
      error: true,
      message: 'user device store unavailable',
    })
    expect(store).toContain('工作环境')
    expect(store).toContain('网关')
    const sshUser = apiErrorMessage(new Response('', { status: 400 }), {
      error: true,
      message: 'sshUser is required',
    })
    expect(sshUser).toContain('SSH 用户名')
    expect(sshUser).not.toContain('sshUser is required')
    const notFound = apiErrorMessage(new Response('', { status: 404 }), { error: true, message: 'not found' })
    expect(notFound).toContain('不存在')
    expect(notFound).not.toBe('not found')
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
