import { afterEach, describe, expect, it } from 'bun:test'
import { createBot } from '../botListApi'
import { botCreatePayload, botFormForItem } from './hostBotSettingsForm'

const realFetch = globalThis.fetch

function jsonResponse(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

function emptyForm() {
  return botFormForItem({
    id: '',
    title: '',
    duty: '',
    workspaceDevice: '',
    workspaceDeviceLabel: '',
  } as never)
}

afterEach(() => {
  globalThis.fetch = realFetch
  delete (globalThis as { window?: unknown }).window
})

describe('bot provision workspace', () => {
  it('asks the server to provision a cloud desktop when no workspace is chosen', () => {
    const form = emptyForm()
    const payload = botCreatePayload(form, '')
    expect(payload.workspaceDevice).toBe('')
    expect(payload.provisionWorkspace).toBe('ubuntu')

    const picked = { ...form, workspaceDevice: 'rt-1' }
    const withDevice = botCreatePayload(picked, '云桌面 1')
    expect(withDevice.workspaceDevice).toBe('rt-1')
    expect(withDevice.provisionWorkspace).toBe('')
  })

  it('sends provisionWorkspace in POST /api/bots', async () => {
    Object.defineProperty(globalThis, 'window', {
      value: { __AUTOAI_API_ORIGIN__: 'https://host.test' },
      configurable: true,
    })
    let calls: Array<{ url: string; init: RequestInit | undefined }> = []
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), init })
      return jsonResponse({ ok: true, data: { id: 'bot-new', title: '新助手', sessionId: 'sess-new' } })
    }) as typeof fetch

    const bot = await createBot({
      title: '新助手',
      workspaceDevice: '',
      provisionWorkspace: 'ubuntu',
    })
    expect(bot.id).toBe('bot-new')
    expect(calls).toHaveLength(1)
    expect(calls[0].url).toBe('https://host.test/api/bots')
    expect(calls[0].init?.method).toBe('POST')
    const body = JSON.parse(String(calls[0].init?.body || '{}'))
    expect(body.workspaceDevice).toBe('')
    expect(body.provisionWorkspace).toBe('ubuntu')
  })

  it('requires either a workspace device or a provision flavor', async () => {
    await expect(createBot({ title: 'x', workspaceDevice: '' })).rejects.toThrow('请为这个助手准备一台云桌面')
  })
})
