import { afterEach, describe, expect, test } from 'bun:test'
import { fetchAccountTerminals, fetchHostTerminals } from './hostTerminalsApi'
import { HOST_HANDLERS } from './hostHandlers'
import type { HostSession } from './hostRpc'
import {
  createCloudTerminal,
  createLocalTerminal,
  listTerminals,
  renameTerminal,
  unbindTerminal,
  updateTerminalRuntime,
} from '@/features/plugin-center/plugin-sdk'
import { setContributionsBot } from '@/features/plugins/contributionHost'

describe('助手作用域终端接口', () => {
  const realFetch = globalThis.fetch
  const prevWindow = globalThis.window
  const calls: { url: string; method: string }[] = []

  function stubFetch(data: unknown = { terminals: [], seeding: false, terminal: { id: 'rt-2' } }) {
    calls.length = 0
    globalThis.fetch = ((input: string | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: String(init?.method || 'GET') })
      return Promise.resolve(
        new Response(JSON.stringify({ ok: true, data }), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        }),
      )
    }) as typeof fetch
  }

  function fakeSession(): HostSession {
    return {
      plugin: 'p',
      view: 'v',
      tabKey: 't',
      grants: () => [],
      sessionId: () => 'sid-1',
      sessionEnv: () => ({}),
      context: () => ({ plugin: 'p', env: {}, visible: true }),
      relay: {} as HostSession['relay'],
      toast: () => undefined,
      resize: () => undefined,
      patchEnv: async () => undefined,
      push: () => undefined,
    }
  }

  afterEach(() => {
    globalThis.fetch = realFetch
    Object.defineProperty(globalThis, 'window', { value: prevWindow, configurable: true })
    setContributionsBot('')
  })

  test('fetchHostTerminals 带 bot 查询且缺省报「bot 必填」', async () => {
    Object.defineProperty(globalThis, 'window', {
      value: { __AUTOAI_API_ORIGIN__: 'https://host.test' },
      configurable: true,
    })
    stubFetch()
    await fetchHostTerminals('bot-1')
    expect(calls.map((c) => c.url)).toEqual(['/api/runtime/terminals?bot=bot-1'])
    await expect(fetchHostTerminals('')).rejects.toThrow('bot 必填')
    await expect(fetchHostTerminals('   ')).rejects.toThrow('bot 必填')
  })

  test('fetchAccountTerminals 仍走账号级旧入口', async () => {
    Object.defineProperty(globalThis, 'window', {
      value: { __AUTOAI_API_ORIGIN__: 'https://host.test' },
      configurable: true,
    })
    stubFetch()
    await fetchAccountTerminals()
    expect(calls.map((c) => c.url)).toEqual(['/api/runtime/terminals'])
  })

  test('宿主 terminals.* 用当前助手拼 ?bot=，未就绪抛 no_bot', async () => {
    Object.defineProperty(globalThis, 'window', {
      value: { __AUTOAI_API_ORIGIN__: 'https://host.test' },
      configurable: true,
    })
    stubFetch()
    setContributionsBot('bot-2')
    const s = fakeSession()
    await HOST_HANDLERS['terminals.list']({} as never, s)
    await HOST_HANDLERS['terminals.createLocal']({} as never, s)
    await HOST_HANDLERS['terminals.createCloud']({} as never, s)
    await HOST_HANDLERS['terminals.rename']({ deviceId: 'rt-1', displayName: 'x' } as never, s)
    await HOST_HANDLERS['terminals.unbind']({ deviceId: 'rt-1' } as never, s)
    expect(calls.map((c) => c.url)).toEqual([
      '/api/runtime/terminals?bot=bot-2',
      '/api/runtime/devices?bot=bot-2',
      '/api/runtime/terminals?bot=bot-2',
      '/api/runtime/terminals/rt-1?bot=bot-2',
      '/api/runtime/terminals/rt-1?bot=bot-2',
    ])
    setContributionsBot('')
    await expect(HOST_HANDLERS['terminals.list']({} as never, s)).rejects.toMatchObject({
      message: '助手未就绪',
      code: 'no_bot',
    })
  })

  test('plugin-sdk 终端函数全部带 bot 查询并校验必填', async () => {
    Object.defineProperty(globalThis, 'window', {
      value: { __AUTOAI_API_ORIGIN__: 'https://host.test' },
      configurable: true,
    })
    stubFetch({ terminals: [], seeding: false, terminal: { id: 'rt-2' } })
    await listTerminals('bot-3')
    await createLocalTerminal('bot-3')
    await createCloudTerminal('bot-3')
    await renameTerminal('bot-3', 'rt-2', '新名字')
    await unbindTerminal('bot-3', 'rt-2')
    await updateTerminalRuntime('bot-3', 'rt-2')
    expect(calls.map((c) => c.url)).toEqual([
      '/api/runtime/terminals?bot=bot-3',
      '/api/runtime/devices?bot=bot-3',
      '/api/runtime/terminals?bot=bot-3',
      '/api/runtime/terminals/rt-2?bot=bot-3',
      '/api/runtime/terminals/rt-2?bot=bot-3',
      '/api/runtime/terminals/rt-2/update?bot=bot-3',
    ])
    await expect(listTerminals('')).rejects.toThrow('bot 必填')
    await expect(createLocalTerminal(' ')).rejects.toThrow('bot 必填')
    await expect(createCloudTerminal('')).rejects.toThrow('bot 必填')
    await expect(renameTerminal('', 'rt-2', 'x')).rejects.toThrow('bot 必填')
    await expect(unbindTerminal('', 'rt-2')).rejects.toThrow('bot 必填')
    await expect(updateTerminalRuntime('', 'rt-2')).rejects.toThrow('bot 必填')
  })
})