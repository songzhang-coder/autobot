import { describe, expect, it } from 'bun:test'
import { getCurrentAuthUserOrNull } from '@/shared/authRuntime'
import {
  installHostPermissionBridge,
  installHostSessionMetaBridge,
  installHostWindowBridge,
} from './hostWindowBindings'

type AnyFn = (...args: any[]) => any

function fakeWin(): Record<string, AnyFn | undefined> & { autoaiAuthSettled?: () => void } {
  return {}
}

describe('installHostWindowBridge', () => {
  it('installs all window handlers and removes them on cleanup', () => {
    const win = fakeWin()
    const calls: unknown[][] = []
    const cleanup = installHostWindowBridge(
      {
        win: win as unknown as Window,
        setChat: (updater) => calls.push(['chat', updater]),
        setLayout: (updater) => calls.push(['layout', updater]),
        setAuthChecked: (checked) => calls.push(['authChecked', checked]),
        bindMainWithBot: (layout, sid) => ({ ...layout, mainSessionId: sid }),
        persistLayout: (next) => calls.push(['persist', next]),
        postNative: (payload) => calls.push(['native', payload]),
        nativeHost: () => false,
        redirectToLogin: () => calls.push(['redirect']),
        hydrateAuthUser: async () => null,
        refreshContributions: () => calls.push(['refresh']),
      },
      win as unknown as Window,
    )
    for (const key of [
      'autoaiNeedLogin',
      'autoaiReady',
      'autoaiLoggedOut',
      'autoaiOffline',
      'autoaiChatState',
      'autoaiChatError',
      'autoaiChatEnvelope',
      'autoaiChatDetached',
      'autoaiRefreshHost',
      'autoaiAuthSettled',
      'autoaiApplyContributions',
    ]) {
      expect(typeof win[key]).toBe('function')
    }
    expect(calls.some((row) => row[0] === 'native' && (row[1] as any).type === 'chatReady')).toBe(true)

    win.autoaiAuthSettled?.()
    expect(calls.some((row) => row[0] === 'authChecked' && row[1] === true)).toBe(true)

    win.autoaiRefreshHost?.()
    expect(calls.some((row) => row[0] === 'refresh')).toBe(true)

    cleanup()
    expect(win.autoaiNeedLogin).toBeUndefined()
    expect(win.autoaiReady).toBeUndefined()
    expect(win.autoaiRefreshHost).toBeUndefined()
    expect(win.autoaiAuthSettled).toBeUndefined()
    expect(win.autoaiApplyContributions).toBeUndefined()
  })

  it('needLogin in web clears auth and redirects; in native it shows browser login state', () => {
    const calls: unknown[][] = []
    const win = fakeWin()
    const chatUpdaters: Array<(prev: any) => any> = []
    const cleanupWeb = installHostWindowBridge(
      {
        setChat: (updater) => chatUpdaters.push(updater as any),
        setLayout: () => undefined,
        setAuthChecked: () => undefined,
        bindMainWithBot: (layout) => layout,
        persistLayout: () => undefined,
        win: win as unknown as Window,
        postNative: () => undefined,
        nativeHost: () => false,
        redirectToLogin: () => calls.push(['redirect']),
        hydrateAuthUser: async () => null,
      },
      win as unknown as Window,
    )
    win.autoaiNeedLogin?.(true)
    expect(calls.some((row) => row[0] === 'redirect')).toBe(true)
    expect(getCurrentAuthUserOrNull()).toBeNull()
    cleanupWeb()

    const nativeWin = fakeWin()
    const chat2: Array<(prev: any) => any> = []
    const cleanupNative = installHostWindowBridge(
      {
        setChat: (updater) => chat2.push(updater as any),
        setLayout: () => undefined,
        setAuthChecked: () => undefined,
        bindMainWithBot: (layout) => layout,
        persistLayout: () => undefined,
        win: nativeWin as unknown as Window,
        postNative: () => undefined,
        nativeHost: () => true,
        redirectToLogin: () => calls.push(['unexpected-redirect']),
        hydrateAuthUser: async () => null,
      },
      nativeWin as unknown as Window,
    )
    nativeWin.autoaiNeedLogin?.(true)
    const nativeNext = chat2[chat2.length - 1]({ loggedIn: true })
    expect(nativeNext.browserLogin).toBe(true)
    expect(nativeNext.loggedIn).toBe(false)
    expect(nativeNext.restoring).toBe(false)
    cleanupNative()
  })

  it('ready in native seeds the auth user immediately and hydrates the display name', async () => {
    const win = fakeWin()
    const chat: Array<(prev: any) => any> = []
    const cleanup = installHostWindowBridge(
      {
        setChat: (updater) => chat.push(updater as any),
        setLayout: () => undefined,
        setAuthChecked: () => undefined,
        bindMainWithBot: (layout) => layout,
        persistLayout: () => undefined,
        win: win as unknown as Window,
        postNative: () => undefined,
        nativeHost: () => true,
        redirectToLogin: () => undefined,
        hydrateAuthUser: async () => ({ id: 'u9', name: '张三' } as any),
      },
      win as unknown as Window,
    )
    win.autoaiReady?.('local')
    const next = chat[chat.length - 1]({ loggedIn: false, restoring: true })
    expect(next.loggedIn).toBe(true)
    expect(next.user).toBe('local')
    await new Promise((r) => setTimeout(r, 0))
    const named = chat[chat.length - 1](next)
    expect(named.user).toBe('u9')
    expect(named.userName).toBe('张三')
    cleanup()
  })

  it('chatState updates chat and [binding session] rebinds layout main session', () => {
    const win = fakeWin()
    const chat: Array<(prev: any) => any> = []
    const layouts: Array<(prev: any) => any> = []
    const persisted: unknown[] = []
    const bound: Array<[unknown, string]> = []
    const cleanup = installHostWindowBridge(
      {
        setChat: (updater) => chat.push(updater as any),
        setLayout: (updater) => layouts.push(updater as any),
        setAuthChecked: () => undefined,
        bindMainWithBot: (layout, sid) => {
          bound.push([layout, sid])
          return { ...layout, mainSessionId: sid, activeBotId: '' }
        },
        persistLayout: (next) => persisted.push(next),
        win: win as unknown as Window,
        postNative: () => undefined,
        nativeHost: () => false,
        redirectToLogin: () => undefined,
        hydrateAuthUser: async () => null,
      },
      win as unknown as Window,
    )
    win.autoaiChatState?.({ sessionId: 's-42', authMessage: '' })
    expect(layouts.length).toBe(1)
    const base = { tabs: [], tabsByBot: {}, activeBotId: '' }
    const nextLayout = layouts[0](base)
    expect(bound.length).toBe(1)
    expect(bound[0][1]).toBe('s-42')
    expect(nextLayout.mainSessionId).toBe('s-42')
    expect(persisted.length).toBe(1)

    const nextChat = chat[0]({ loggedIn: true, authMessage: 'old' })
    expect(nextChat.bindTabKey).toBeUndefined()
    cleanup()
  })
})

describe('installHostPermissionBridge', () => {
  it('shows the focused session request, queues background ones, and cleans up', () => {
    const win = fakeWin()
    const pending: { current: Record<string, any> } = { current: {} }
    const mainSidRef = { current: 's1' }
    const perms: Array<(prev: any) => any> = []
    const native: unknown[] = []
    const cleanup = installHostPermissionBridge(
      {
        win: win as unknown as Window,
        pending,
        mainSidRef,
        setPerm: (value) => perms.push((typeof value === 'function' ? value : () => value) as any),
        postNative: (payload) => native.push(payload),
      },
      win as unknown as Window,
    )
    win.autoaiPermissionRequest?.({ requestId: 'r1', sessionId: 's1', toolName: 'Bash' })
    expect(perms.length).toBe(1)
    const first = perms[0](null)
    expect(first.requestId).toBe('r1')
    expect(native.some((p: any) => p.type === 'permissionBlocking' && p.blocking === true)).toBe(true)

    win.autoaiPermissionRequest?.({ requestId: 'r2', sessionId: 's2', toolName: 'Read' })
    expect(pending.current.s2.requestId).toBe('r2')
    expect(perms.length).toBe(1)

    win.autoaiPermissionRequest?.({ requestId: '', sessionId: 's1' })
    expect(perms.length).toBe(1)

    cleanup()
    expect(win.autoaiPermissionRequest).toBeUndefined()
  })
})

describe('installHostSessionMetaBridge', () => {
  it('merges attached env and marks the session env ready', () => {
    const win = fakeWin()
    const bucketUpdaters: Array<(prev: any) => any> = []
    const readyUpdaters: Array<(prev: any) => any> = []
    const cleanup = installHostSessionMetaBridge(
      {
        win: win as unknown as Window,
        setBuckets: (updater) => bucketUpdaters.push(updater as any),
        setEnvReadyBySession: (updater) => readyUpdaters.push(updater as any),
      },
      win as unknown as Window,
    )
    win.autoaiSessionMetaAttach?.({ sessionId: 's1', env: { A: '1' } })
    const buckets = bucketUpdaters[0]({ s1: { draft: 'hi', env: { B: '2' } } })
    expect(buckets.s1.env).toEqual({ B: '2', A: '1' })
    expect(buckets.s1.draft).toBe('hi')
    expect(readyUpdaters[0]({})).toEqual({ s1: true })
    cleanup()
    expect(win.autoaiSessionMetaAttach).toBeUndefined()
  })
})
