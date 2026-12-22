import { afterEach, describe, expect, test } from 'bun:test'
import {
  fetchWakeHistory,
  pauseBotWake,
  rerunWakeRun,
  resumeBotWake,
} from './api'

const originalFetch = globalThis.fetch
const g = globalThis as { window?: unknown }
const originalWindow = g.window
const fakeWindow = { __AUTOAI_API_ORIGIN__: 'https://host.test' }

function mockFetch(handler: (url: string, init?: RequestInit) => Response | Promise<Response>) {
  globalThis.fetch = ((input: RequestInfo | URL, init?: RequestInit) =>
    Promise.resolve(handler(String(input), init))) as typeof fetch
}

afterEach(() => {
  globalThis.fetch = originalFetch
  g.window = originalWindow
})

describe('task history api', () => {
  test('fetchWakeHistory builds gateway query and parses data', async () => {
    g.window = fakeWindow
    let seen = ''
    mockFetch((url) => {
      seen = url
      return new Response(
        JSON.stringify({
          ok: true,
          data: {
            botId: 'b1',
            paused: false,
            pausedAt: null,
            runs: [{ wakeId: 'w1', status: 'failed' }],
            queue: [],
            counts: { runs: 1, queue: 0, failed: 1 },
          },
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      )
    })
    const data = await fetchWakeHistory('rt-1', { botId: 'b1', status: 'failed', limit: 20 })
    expect(seen).toContain('/api/runtime/nodes/rt-1/wake-history?')
    expect(seen).toContain('botId=b1')
    expect(seen).toContain('status=failed')
    expect(seen).toContain('limit=20')
    expect(data.counts.failed).toBe(1)
  })

  test('fetchWakeHistory maps HTTP errors to Chinese text', async () => {
    g.window = fakeWindow
    mockFetch(() =>
      new Response(JSON.stringify({ message: '节点当前离线（没有到该节点的连接）' }), {
        status: 503,
        headers: { 'content-type': 'application/json' },
      }),
    )
    await expect(fetchWakeHistory('rt-1', { botId: 'b1' })).rejects.toThrow('节点当前离线')
  })

  test('pause/resume/rerun post wake-controls with expected body', async () => {
    g.window = fakeWindow
    const bodies: string[] = []
    mockFetch((url, init) => {
      bodies.push(String(url) + ' ' + String(init?.body || ''))
      return new Response(JSON.stringify({ ok: true, data: { ok: true } }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      })
    })
    await pauseBotWake('b1')
    await resumeBotWake('b1')
    await rerunWakeRun('b1', 'w1')
    expect(bodies[0]).toContain('/api/v2/wake-controls')
    expect(bodies[0]).toContain('"action":"pause"')
    expect(bodies[1]).toContain('"action":"resume"')
    expect(bodies[2]).toContain('"action":"rerun"')
    expect(bodies[2]).toContain('"wakeId":"w1"')
  })
})
