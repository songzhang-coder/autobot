import { describe, expect, it } from 'bun:test'
import type { PluginContributionsSnapshot } from './contributionHost'
import {
  applyPluginContributionsBody,
  pluginVisibleSessionEnv,
  setContributionsTerminal,
  setPluginRequestScope,
  withTerminal,
} from './contributionHost'

const empty: PluginContributionsSnapshot = {
  settings: [],
  commands: [],
  sessionFields: [],
  views: [],
  overlays: [],
  subscriptions: [],
  envVisible: {},
  plugins: [],
}

describe('pluginVisibleSessionEnv', () => {
  it('keeps only keys visible to the plugin', () => {
    const snap: PluginContributionsSnapshot = {
      ...empty,
      envVisible: { files: ['CWD'], git: ['CWD', 'WS_GIT_REPO'] },
    }
    const env = { CWD: '/w', WS_GIT_BRANCH: 'dev', WS_GIT_REPO: 'r', REMOTE_HOST: 'h' }
    expect(pluginVisibleSessionEnv(snap, 'files', env)).toEqual({ CWD: '/w' })
    expect(pluginVisibleSessionEnv(snap, 'git', env)).toEqual({ CWD: '/w', WS_GIT_REPO: 'r' })
    expect(pluginVisibleSessionEnv(snap, 'other', env)).toEqual({})
  })

  it('reads envVisible from the contributions body', () => {
    setContributionsTerminal('rt-linux000000001')
    const snap = applyPluginContributionsBody({
      terminal: { id: 'rt-linux000000001', os: 'linux' },
      envVisible: { git: ['CWD', 'WS_GIT_REPO'] },
    })
    expect(snap.envVisible).toEqual({ git: ['CWD', 'WS_GIT_REPO'] })
  })
})

describe('withTerminal bot', () => {
  it('keeps the bot passed for this call after the dialog scope is cleared', () => {
    setPluginRequestScope('bot-a', 'term-a')
    try {
      expect(withTerminal('/api/user/env/llm')).toBe('/api/user/env/llm?terminal=term-a&bot=bot-a')
      setPluginRequestScope('', '')
      expect(withTerminal('/api/user/env/llm', 'term-b', 'bot-b')).toBe(
        '/api/user/env/llm?terminal=term-b&bot=bot-b',
      )
    } finally {
      setPluginRequestScope('', '')
    }
  })
})

describe('contributions terminal', () => {
  it('fetches the bound terminal and keeps its snapshot', async () => {
    const urls: string[] = []
    const realFetch = globalThis.fetch
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      urls.push(String(input))
      return new Response(JSON.stringify({ success: true, data: { terminal: { id: 'pc 01', os: 'windows' }, plugins: ['win-only'] } }), {
        headers: { 'Content-Type': 'application/json' },
      })
    }) as typeof fetch
    try {
      setContributionsTerminal('pc 01')
      await new Promise((r) => setTimeout(r, 0))
      expect(urls).toEqual(['/api/plugins/contributions?terminal=pc+01'])
      expect(withTerminal('/api/plugins/x/view?entry=a')).toBe('/api/plugins/x/view?entry=a&terminal=pc+01')
      expect(withTerminal('/api/plugins/x/view?entry=a', 'desk-other')).toBe(
        '/api/plugins/x/view?entry=a&terminal=desk-other',
      )

      const kept = applyPluginContributionsBody({ terminal: { id: 'rt-other', os: 'linux' }, plugins: ['other'] })
      expect(kept.plugins).toEqual(['win-only'])

      setContributionsTerminal('rt-linux000000001')
      await new Promise((r) => setTimeout(r, 0))
      expect(urls[1]).toBe('/api/plugins/contributions?terminal=rt-linux000000001')
      expect(
        applyPluginContributionsBody({
          terminal: { id: 'rt-linux000000001', os: 'linux' },
          plugins: ['linux'],
        }).plugins,
      ).toEqual(['linux'])
    } finally {
      globalThis.fetch = realFetch
    }
  })
})

describe('slot contributions', () => {
  it('reads llmSlots and workspaceSlots from the contributions body', () => {
    const realFetch = globalThis.fetch
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ success: true, data: {} }), {
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch
    try {
      setContributionsTerminal('rt-llm-slots-1')
      const snap = applyPluginContributionsBody({
        terminal: { id: 'rt-llm-slots-1' },
        llmSlots: [{ plugin: 'llm', pluginId: 'llm', action: 'listLlmSlots', view: 'settings' }],
        workspaceSlots: [{ plugin: 'desk', pluginId: 'desk', action: 'listWorkspaceSlots', view: 'main' }],
      })
      expect(snap.llmSlots).toEqual([
        { plugin: 'llm', pluginId: 'llm', action: 'listLlmSlots', view: 'settings' },
      ])
      expect(snap.workspaceSlots).toEqual([
        { plugin: 'desk', pluginId: 'desk', action: 'listWorkspaceSlots', view: 'main' },
      ])
    } finally {
      globalThis.fetch = realFetch
      setContributionsTerminal('')
    }
  })
})
