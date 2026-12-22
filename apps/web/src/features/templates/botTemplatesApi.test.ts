import { afterEach, describe, expect, it } from 'bun:test'
import { fetchBotTemplates, normalizeBotTemplate } from './botTemplatesApi'

const realFetch = globalThis.fetch
const g = globalThis as { window?: unknown }
const realWindow = g.window

afterEach(() => {
  globalThis.fetch = realFetch
  g.window = realWindow
})

type Call = { url: string; init?: RequestInit }

function fakeWindow(origin = 'https://gw.example.com') {
  g.window = { location: { origin, href: origin + '/', search: '', pathname: '/' } }
}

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

const sampleTemplate = {
  id: 'daily-briefing',
  name: '每日简报',
  desc: '每天定时生成简报',
  category: 'daily',
  promptSkills: ['按条汇总进展'],
  wakeCron: [{ id: 'daily', expr: '0 9 * * *', tz: 'Asia/Shanghai', text: '每日简报' }],
  tools: [
    {
      name: 'read_file',
      required: true,
      defaultEnabled: true,
      note: '读取工作区文件',
      configHint: '',
    },
  ],
  memoryHints: ['手工维护 MEMORY.md'],
  previewSample: '示例简报',
  boundaries: ['v2 runtime 节点默认 permissionPolicy=deny'],
  createHints: ['创建后通过 PATCH /api/bots/{id} 设置 wakeCron'],
}

describe('bot templates api client', () => {
  it('lists templates from GET /api/bot-templates and unwraps the {ok,data} envelope', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: [sampleTemplate], total: 1 })
    const rows = await fetchBotTemplates()
    expect(rows).toHaveLength(1)
    expect(rows[0].id).toBe('daily-briefing')
    expect(rows[0].name).toBe('每日简报')
    expect(rows[0].wakeCron[0].expr).toBe('0 9 * * *')
    expect(rows[0].tools[0]).toMatchObject({
      name: 'read_file',
      required: true,
      defaultEnabled: true,
      note: '读取工作区文件',
      configHint: '',
    })
    expect(rows[0].boundaries[0]).toContain('permissionPolicy=deny')
    expect(calls).toHaveLength(1)
    expect(calls[0].url).toEndWith('/api/bot-templates')
    expect(calls[0].init?.method || 'GET').toBe('GET')
  })

  it('returns an empty list when data is empty', async () => {
    fakeWindow()
    mockFetch({ ok: true, data: [], total: 0 })
    await expect(fetchBotTemplates()).resolves.toEqual([])
  })

  it('surfaces a Chinese login-expired message when the envelope reports unauthenticated', async () => {
    fakeWindow()
    mockFetch({ error: true, message: 'unauthenticated' }, 401)
    await expect(fetchBotTemplates()).rejects.toThrow('登录已过期或未登录')
  })

  it('drops malformed template rows without crashing the list', async () => {
    fakeWindow()
    mockFetch({
      ok: true,
      data: [
        sampleTemplate,
        { id: '', name: '缺 id' },
        { id: 'no-name', name: '' },
        null,
      ],
      total: 4,
    })
    const rows = await fetchBotTemplates()
    expect(rows.map((row) => row.id)).toEqual(['daily-briefing'])
  })

  it('normalizes missing arrays and non-boolean tool flags safely', () => {
    const row = normalizeBotTemplate({
      id: ' price-watch ',
      name: ' 网页价格监测 ',
      desc: ' 抓取价格 ',
      category: 'monitor',
      tools: [
        { name: 'exec', required: true, defaultEnabled: false },
        { name: '' },
        'not-a-tool',
      ],
    })
    expect(row?.id).toBe('price-watch')
    expect(row?.name).toBe('网页价格监测')
    expect(row?.promptSkills).toEqual([])
    expect(row?.wakeCron).toEqual([])
    expect(row?.memoryHints).toEqual([])
    expect(row?.boundaries).toEqual([])
    expect(row?.createHints).toEqual([])
    expect(row?.tools).toEqual([
      { name: 'exec', required: true, defaultEnabled: false, note: '', configHint: '' },
    ])
  })

  it('drops wake cron entries without an expr', () => {
    const row = normalizeBotTemplate({
      ...sampleTemplate,
      wakeCron: [{ id: 'bad', expr: '  ' }, { id: 'ok', expr: '0 9 * * *', tz: 'UTC' }],
    })
    expect(row?.wakeCron).toEqual([{ id: 'ok', expr: '0 9 * * *', tz: 'UTC', text: '' }])
  })
})
