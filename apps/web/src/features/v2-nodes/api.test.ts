import { afterEach, describe, expect, it } from 'bun:test'
import {
  assignNodeBot,
  createNode,
  getNode,
  listNodeAudit,
  listNodeBots,
  listNodes,
  nodeAuditQuery,
  previewNodeName,
  renameNode,
  revokeNodeToken,
  rotateNodeToken,
  runNodePrompt,
  unassignNodeBot,
} from './api'

const realFetch = globalThis.fetch
const g = globalThis as { window?: unknown; localStorage?: unknown }
const realWindow = g.window
const realLocalStorage = g.localStorage

afterEach(() => {
  globalThis.fetch = realFetch
  g.window = realWindow
  g.localStorage = realLocalStorage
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

describe('v2 nodes api client', () => {
  it('lists nodes and unwraps the {ok,data} envelope', async () => {
    fakeWindow()
    const calls = mockFetch({
      ok: true,
      data: [
        {
          id: 'uuid-1',
          nodeId: 'rt-0000000000000001',
          name: '本地节点',
          status: 'online',
          online: true,
          assignedBotCount: 2,
          tokens: [{ id: 'tk-1', tokenPrefix: 'nt_abcd12', createdAt: '2026-12-22T00:00:00Z' }],
        },
      ],
      total: 1,
    })
    const nodes = await listNodes()
    expect(nodes).toHaveLength(1)
    expect(nodes[0].online).toBe(true)
    expect(nodes[0].assignedBotCount).toBe(2)
    expect(nodes[0].tokens[0].tokenPrefix).toBe('nt_abcd12')
    expect(calls[0].url).toContain('/api/runtime/nodes')
    expect(calls[0].init?.method || 'GET').toBe('GET')
  })

  it('creates a node and only surfaces the plaintext token in the create response', async () => {
    fakeWindow()
    const calls = mockFetch(
      {
        ok: true,
        data: {
          node: { id: 'uuid-2', nodeId: 'rt-0000000000000002', name: '新节点', online: false, assignedBotCount: 0, tokens: [] },
          token: { id: 'tk-2', nodeId: 'rt-0000000000000002', tokenPrefix: 'nt_zzzzzz', token: 'nt_fake_token_only_once' },
        },
      },
      201,
    )
    const result = await createNode({ nodeId: 'rt-0000000000000002', name: '新节点' })
    expect(result.node.name).toBe('新节点')
    expect(result.token?.token).toBe('nt_fake_token_only_once')
    expect(calls[0].init?.method).toBe('POST')
    expect(String(calls[0].init?.body)).toContain('rt-0000000000000002')
  })

  it('rotates a token and never writes it to localStorage', async () => {
    fakeWindow()
    const stored: string[] = []
    g.localStorage = {
      setItem: (k: string, v: string) => {
        stored.push(k + '=' + v)
      },
      getItem: () => null,
      removeItem: () => undefined,
    }
    mockFetch({
      ok: true,
      data: { token: { id: 'tk-3', nodeId: 'rt-0000000000000003', tokenPrefix: 'nt_yyyyyy', token: 'nt_fake_rotated_once' } },
    })
    const issued = await rotateNodeToken('uuid-3', true)
    expect(issued.token).toBe('nt_fake_rotated_once')
    expect(stored).toHaveLength(0)
  })

  it('revokes a token with DELETE and encodes the token id in the path', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { revoked: true, tokenId: 'tk/9' } })
    await revokeNodeToken('rt-0000000000000004', 'tk/9')
    expect(calls[0].init?.method).toBe('DELETE')
    expect(calls[0].url).toContain('/api/runtime/nodes/rt-0000000000000004/tokens/tk%2F9')
  })

  it('renames a node with PATCH and rejects an invalid local name before calling the gateway', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { id: 'uuid-5', nodeId: 'rt-0000000000000005', name: '改名后', online: false, assignedBotCount: 0, tokens: [] } })
    const renamed = await renameNode('uuid-5', '改名后')
    expect(renamed.name).toBe('改名后')
    expect(calls[0].init?.method).toBe('PATCH')
    await expect(renameNode('uuid-5', '   ')).rejects.toThrow(/1..64/)
    expect(calls).toHaveLength(1)
  })

  it('queries audit with limit / beforeId / eventType and normalizes the page', async () => {
    fakeWindow()
    const calls = mockFetch({
      ok: true,
      data: {
        items: [
          {
            id: 42,
            nodeId: 'rt-0000000000000006',
            userId: 'u1',
            eventType: 'provider.push',
            detail: { providerId: 'p1', apiKey: '***' },
            createdAt: '2026-12-22T00:00:00Z',
          },
        ],
        nextBeforeId: 42,
      },
    })
    const page = await listNodeAudit('rt-0000000000000006', { limit: 2, beforeId: 100, eventType: 'provider.push' })
    expect(page.items).toHaveLength(1)
    expect(page.nextBeforeId).toBe(42)
    const url = new URL(calls[0].url)
    expect(url.searchParams.get('limit')).toBe('2')
    expect(url.searchParams.get('beforeId')).toBe('100')
    expect(url.searchParams.get('eventType')).toBe('provider.push')
  })

  it('omits empty audit params and falls back to nextBeforeId=0', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { items: [], nextBeforeId: null } })
    const page = await listNodeAudit('uuid-7', { limit: 50, eventType: '' })
    expect(nodeAuditQuery({ limit: 50, beforeId: 0, eventType: '' })).toBe('limit=50')
    expect(calls[0].url).toEndWith('/audit?limit=50')
    expect(page.nextBeforeId).toBe(0)
  })

  it('lists and (un)assigns bots', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: [{ botId: 'b1', title: '助手', ownerNodeId: 'rt-0000000000000008', configVersion: 2 }] })
    const bots = await listNodeBots('uuid-8')
    expect(bots[0].botId).toBe('b1')
    expect(calls[0].url).toContain('/api/runtime/nodes/uuid-8/bots')

    const assignCalls = mockFetch({ ok: true, data: { assigned: [{ botId: 'b2' }] } })
    const assigned = await assignNodeBot('uuid-8', 'b2')
    expect(assigned[0].botId).toBe('b2')
    expect(assignCalls[0].init?.method).toBe('POST')

    const deleteCalls = mockFetch({ ok: true, data: { unassigned: true, botId: 'b2' } })
    await unassignNodeBot('uuid-8', 'b2')
    expect(deleteCalls[0].init?.method).toBe('DELETE')
    expect(deleteCalls[0].url).toContain('/api/runtime/nodes/uuid-8/bots/b2')
  })

  it('sends a debug prompt and reports queued results', async () => {
    fakeWindow()
    const calls = mockFetch({
      ok: true,
      data: { turnId: 'turn-1', sessionId: 's1', queued: true, nodeId: 'rt-0000000000000009' },
    })
    const result = await runNodePrompt('rt-0000000000000009', { botId: 'b1', text: '你好' })
    expect(result.turnId).toBe('turn-1')
    expect(calls[0].init?.method).toBe('POST')
    expect(String(calls[0].init?.body)).toContain('你好')
  })

  it('maps gateway failures to actionable Chinese text', async () => {
    fakeWindow()
    mockFetch({ ok: false, error: true, message: 'node not found' }, 404)
    await expect(getNode('rt-00000000deadbeef')).rejects.toThrow(/没有权限|不存在/)
  })

  it('previews node names with a 12-character cap', () => {
    expect(previewNodeName('短名')).toBe('短名')
    expect(previewNodeName('一二三四五六七八九十十一十二十三')).toBe('一二三四五六七八九十十一…')
  })
})
