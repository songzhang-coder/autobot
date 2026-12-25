import { describe, expect, it } from 'bun:test'
import { applyLocalGit, fetchInstalledRows, fetchLocalGit, type PluginRow } from './api'

const g = globalThis as { window?: unknown }
const realWindow = g.window

function jsonResponse(data: unknown): Response {
  return new Response(JSON.stringify({ ok: true, data }), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('local plugin quick load', () => {
  it('fetchInstalledRows only reads installed plugins, without workspace git', async () => {
    g.window = { __AUTOAI_API_ORIGIN__: 'https://host.test' }
    const calls: string[] = []
    const original = globalThis.fetch
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input)
      calls.push(url)
      if (url.includes('/api/plugins/installed')) {
        return jsonResponse([{ name: 'llm', displayName: '模型', version: '1.2.0', updateAvailable: true }])
      }
      throw new Error('unexpected ' + url)
    }) as typeof fetch
    try {
      const rows = await fetchInstalledRows({ botId: 'bot-1', terminal: 'rt-1' })
      expect(rows).toHaveLength(1)
      expect(rows[0]).toMatchObject({
        id: 'llm',
        name: 'llm',
        displayName: '模型',
        version: '1.2.0',
        installed: true,
        dirty: false,
        ahead: 0,
        updateAvailable: true,
      })
      expect(calls).toHaveLength(1)
      expect(calls[0]).toContain('/api/plugins/installed')
      expect(calls[0]).toContain('bot=bot-1')
      expect(calls[0]).not.toContain('/api/plugins/local')
    } finally {
      globalThis.fetch = original
    }
  })

  it('fetchLocalGit reads workspace git status with fetch=0 by default', async () => {
    const calls: string[] = []
    const original = globalThis.fetch
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input)
      calls.push(url)
      return jsonResponse([{ name: 'llm', dirty: true, ahead: 2 }])
    }) as typeof fetch
    try {
      const git = await fetchLocalGit({ botId: 'bot-2' })
      expect(git).toEqual([{ name: 'llm', dirty: true, ahead: 2 }])
      expect(calls).toHaveLength(1)
      expect(calls[0]).toContain('/api/plugins/local')
      expect(calls[0]).toContain('fetch=0')
      expect(calls[0]).toContain('bot=bot-2')
    } finally {
      globalThis.fetch = original
    }
  })

  it('applyLocalGit merges dirty/ahead back into installed rows', () => {
    const rows: PluginRow[] = [
      {
        id: 'llm',
        name: 'llm',
        displayName: '模型',
        description: '',
        iconUrl: '',
        installed: true,
        version: '1.2.0',
        projectId: 0,
        dirty: false,
        ahead: 0,
        updateAvailable: false,
        unavailable: '',
      },
      {
        id: 'desk',
        name: 'desk',
        displayName: '远控',
        description: '',
        iconUrl: '',
        installed: true,
        version: '',
        projectId: 0,
        dirty: false,
        ahead: 0,
        updateAvailable: false,
        unavailable: '',
      },
    ]
    const merged = applyLocalGit(rows, [{ name: 'llm', dirty: true, ahead: 3 }])
    expect(merged[0].dirty).toBe(true)
    expect(merged[0].ahead).toBe(3)
    expect(merged[1].dirty).toBe(false)
    expect(merged[1].ahead).toBe(0)
  })
})