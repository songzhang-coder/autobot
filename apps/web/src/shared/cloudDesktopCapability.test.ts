import { afterEach, describe, expect, it } from 'bun:test'
import { fetchAuthMeInfo, hydrateAuthUser } from './auth'
import { clearCurrentAuthUser, getCloudDesktopEnabled } from './authRuntime'

const realFetch = globalThis.fetch
const g = globalThis as { window?: unknown }
const realWindow = g.window

afterEach(() => {
  globalThis.fetch = realFetch
  g.window = realWindow
  clearCurrentAuthUser()
})

function mockMe(payload: unknown) {
  globalThis.fetch = (async () =>
    new Response(JSON.stringify(payload), {
      status: 200,
      headers: { 'content-type': 'application/json' },
    })) as typeof fetch
}

// P78-K1：正式环境设置 WS_CLOUD_DESKTOP=0 后，/api/auth/me 的 cloudDesktopEnabled=false，
// 前端据此隐藏「新建 Ubuntu 云桌面」入口；未返回该字段时按开启兼容旧网关。
describe('cloudDesktopEnabled capability', () => {
  it('hydrates false when backend disables cloud desktop', async () => {
    g.window = { __AUTOAI_API_ORIGIN__: 'https://host.test' }
    mockMe({ ok: true, data: { user: { id: 'u1', name: 'u1' }, localLogin: false, cloudDesktopEnabled: false } })
    const info = await fetchAuthMeInfo()
    expect(info.cloudDesktopEnabled).toBe(false)
    await hydrateAuthUser()
    expect(getCloudDesktopEnabled()).toBe(false)
  })

  it('defaults to enabled when the field is absent (older gateway)', async () => {
    g.window = { __AUTOAI_API_ORIGIN__: 'https://host.test' }
    mockMe({ ok: true, data: { user: { id: 'u1', name: 'u1' }, localLogin: true } })
    const info = await fetchAuthMeInfo()
    expect(info.cloudDesktopEnabled).toBe(true)
    await hydrateAuthUser()
    expect(getCloudDesktopEnabled()).toBe(true)
  })
})
