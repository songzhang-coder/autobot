import { describe, expect, it } from 'bun:test'
import { responseErrorText } from './api'

describe('shared api responseErrorText', () => {
  it('maps JSON envelope errors through apiErrorMessage', async () => {
    const res = new Response(JSON.stringify({ error: true, message: 'forbidden' }), {
      status: 403,
      statusText: 'Forbidden',
    })
    expect(await responseErrorText(res)).toContain('没有权限')
  })

  it('turns HTML gateway failures into actionable Chinese', async () => {
    const res = new Response('<html>bad gateway</html>', { status: 502, statusText: 'Bad Gateway' })
    const text = await responseErrorText(res)
    expect(text).toContain('网关暂时不可用')
    expect(text).toContain('502')
  })

  it('does not leak raw English statusText for client errors', async () => {
    const res = new Response('Bad Request', { status: 400, statusText: 'Bad Request' })
    const text = await responseErrorText(res)
    expect(text).toContain('请求失败')
    expect(text).not.toContain('Bad Request')
  })
})
