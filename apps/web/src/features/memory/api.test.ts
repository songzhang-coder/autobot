import { afterEach, describe, expect, it } from 'bun:test'
import { createMemory, forgetMemory, listMemories, updateMemory } from './api'

const realFetch = globalThis.fetch
const g = globalThis as { window?: unknown }
const realWindow = g.window

afterEach(() => {
  globalThis.fetch = realFetch
  g.window = realWindow
})

type Call = { url: string; init?: RequestInit }

function mockFetch(payload: unknown, status = 200): Call[] {
  const calls: Call[] = []
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init })
    return new Response(JSON.stringify(payload), {
      status,
      headers: { 'content-type': 'application/json' },
    })
  }) as typeof fetch
  return calls
}

function fakeWindow(origin = 'https://gw.example.com') {
  g.window = { location: { origin, href: origin + '/', search: '', pathname: '/' } }
}

const row = {
  id: 'mem-1',
  botId: 'bot-1',
  layer: 'profile',
  key: 'lang',
  content: '用户偏好中文',
  source: 'web',
  provenance: '',
  createdAt: 1800000000,
  updatedAt: 1800000000,
}

describe('memory api client', () => {
  it('lists and searches memories through the node memory proxy', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { items: [row], count: 1 } })
    const items = await listMemories('rt-0000000000000001', { botId: 'bot-1', layer: 'profile', limit: 50 })
    expect(items).toHaveLength(1)
    expect(items[0].content).toBe('用户偏好中文')
    expect(calls[0].url).toContain('/api/runtime/nodes/rt-0000000000000001/memories?botId=bot-1&layer=profile&limit=50')
    expect(calls[0].init?.method || 'GET').toBe('GET')

    const calls2 = mockFetch({ ok: true, data: { items: [] } })
    await listMemories('rt-0000000000000001', { botId: 'bot-1', q: '咖啡', limit: 20 })
    expect(calls2[0].url).toContain('q=%E5%92%96%E5%95%A1')
  })

  it('creates a memory with source=web decided server-side and validates locally', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { item: row } }, 201)
    const created = await createMemory('rt-0000000000000001', {
      botId: 'bot-1',
      layer: 'profile',
      key: 'lang',
      content: '用户偏好中文',
    })
    expect(created.id).toBe('mem-1')
    expect(calls[0].init?.method).toBe('POST')
    const body = JSON.parse(String(calls[0].init?.body))
    expect(body).toEqual({ botId: 'bot-1', layer: 'profile', key: 'lang', content: '用户偏好中文' })
    expect(body.source).toBeUndefined()

    await expect(
      createMemory('rt-0000000000000001', { botId: 'bot-1', layer: 'profile', key: '', content: '   ' }),
    ).rejects.toThrow('内容')
  })

  it('updates and forgets memories with botId scoping', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { item: { ...row, content: '新内容' } } })
    const updated = await updateMemory('rt-0000000000000001', 'mem-1', {
      botId: 'bot-1',
      layer: 'projects',
      key: 'lang',
      content: '新内容',
    })
    expect(updated.content).toBe('新内容')
    expect(calls[0].url).toContain('/api/runtime/nodes/rt-0000000000000001/memories/mem-1')
    expect(calls[0].init?.method).toBe('PATCH')

    const calls2 = mockFetch({ ok: true, data: { forgotten: true } })
    const forgotten = await forgetMemory('rt-0000000000000001', 'mem-1', 'bot-1')
    expect(forgotten).toBe(true)
    expect(calls2[0].url).toContain('/memories/mem-1?botId=bot-1')
    expect(calls2[0].init?.method).toBe('DELETE')
  })

  it('throws actionable Chinese text on HTTP failures', async () => {
    fakeWindow()
    mockFetch({ ok: false, message: '记忆不存在或已被忘记，请刷新列表后重试' }, 404)
    await expect(
      updateMemory('rt-0000000000000001', 'mem-404', { botId: 'bot-1', content: 'x' }),
    ).rejects.toThrow('记忆不存在')
    mockFetch({ ok: false, message: 'node offline' }, 409)
    await expect(listMemories('rt-0000000000000001', { botId: 'bot-1', limit: 50 })).rejects.toThrow('节点')
  })
})
