import { afterEach, describe, expect, it } from 'bun:test'
import { fetchBotTemplatePreview, normalizeBotTemplatePreview } from './botTemplatesApi'
import { templatePreviewFailureText } from './templateModel'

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

const samplePreview = {
  templateId: 'daily-briefing',
  name: '每日简报',
  firstPrompt: '你被「每日简报」的周期唤醒触发（mock）。请按岗位要求执行。',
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
  assistantOutput: '【每日简报 · 示例】今日无新增',
  mock: true,
  previewNote: '试运行预览，未调用模型：以下内容为确定性 mock 示例。',
}

describe('bot template preview api client', () => {
  it('fetches GET /api/bot-templates/{id}/preview and unwraps the envelope', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: samplePreview })
    const preview = await fetchBotTemplatePreview('daily-briefing')
    expect(preview.templateId).toBe('daily-briefing')
    expect(preview.name).toBe('每日简报')
    expect(preview.mock).toBe(true)
    expect(preview.previewNote).toContain('试运行预览，未调用模型')
    expect(preview.wakeCron[0].expr).toBe('0 9 * * *')
    expect(preview.tools[0].name).toBe('read_file')
    expect(calls).toHaveLength(1)
    expect(calls[0].url).toEndWith('/api/bot-templates/daily-briefing/preview')
    expect(calls[0].init?.method || 'GET').toBe('GET')
  })

  it('encodes template ids in the preview path', async () => {
    fakeWindow()
    const calls = mockFetch({ ok: true, data: { ...samplePreview, templateId: 'price watch', name: '价格' } })
    await fetchBotTemplatePreview('price watch')
    expect(calls[0].url).toEndWith('/api/bot-templates/price%20watch/preview')
  })

  it('surfaces the readable Chinese 404 message for unknown templates', async () => {
    fakeWindow()
    mockFetch({ error: true, message: '未找到模板：does-not-exist' }, 404)
    await expect(fetchBotTemplatePreview('does-not-exist')).rejects.toThrow('未找到模板：does-not-exist')
  })

  it('normalizes malformed preview payloads safely', () => {
    expect(normalizeBotTemplatePreview(null)).toBeNull()
    expect(normalizeBotTemplatePreview({ templateId: '', name: 'x' })).toBeNull()
    expect(normalizeBotTemplatePreview({ templateId: 'x', name: '' })).toBeNull()
    const preview = normalizeBotTemplatePreview({
      templateId: ' github-watch ',
      name: ' GitHub 值守 ',
      firstPrompt: ' prompt ',
      assistantOutput: ' output ',
      previewNote: ' note ',
      mock: false,
      wakeCron: [{ id: 'w', expr: '0 9 * * 1-5', tz: 'Asia/Shanghai', text: '巡检' }],
      tools: [{ name: 'exec', required: true, defaultEnabled: false, note: '默认关闭' }],
    })
    expect(preview).not.toBeNull()
    expect(preview?.templateId).toBe('github-watch')
    expect(preview?.name).toBe('GitHub 值守')
    expect(preview?.mock).toBe(false)
    expect(preview?.wakeCron[0].expr).toBe('0 9 * * 1-5')
    expect(preview?.tools).toEqual([
      { name: 'exec', required: true, defaultEnabled: false, note: '默认关闭', configHint: '' },
    ])
  })

  it('turns preview loading failures into actionable Chinese messages', () => {
    expect(templatePreviewFailureText(new Error('unauthenticated'))).toContain('登录状态已失效')
    expect(templatePreviewFailureText(new Error('403 forbidden'))).toContain('没有权限查看预览')
    expect(templatePreviewFailureText(new Error('未找到模板：nope'))).toContain('模板不存在或网关版本过旧')
    expect(templatePreviewFailureText(new Error('failed to fetch'))).toContain('无法连接网关')
  })
})
