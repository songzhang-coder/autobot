import { describe, expect, it } from 'bun:test'
import {
  DEFAULT_PLUGIN_PANEL_WIDTH,
  EMPTY_LAYOUT,
  MIN_PLUGIN_PANEL_WIDTH,
  type HostTab,
  type HostTabLayout,
} from './hostContentTabs'
import {
  PLUGIN_THUMB_WIDTH,
  mountedPluginTabsFor,
  pluginShowIcon,
  pluginThumbScaleVars,
  shelfTabKeySet,
} from './hostPluginColumnModel'

const tab = (key: string, typeId: string): HostTab => ({
  key,
  typeId,
  title: key.toUpperCase(),
  closable: true,
})

describe('hostPluginColumnModel pluginThumbScaleVars', () => {
  it('derives 16:9 thumbnail source size and scale from panel width', () => {
    expect(pluginThumbScaleVars(640)).toEqual({
      '--thumb-src-w': '640px',
      '--thumb-src-h': '360px',
      '--thumb-scale': String(PLUGIN_THUMB_WIDTH / 640),
    })
  })

  it('falls back to the default width and clamps to the minimum width', () => {
    const fallback = pluginThumbScaleVars(undefined)
    expect(fallback['--thumb-src-w']).toBe(`${DEFAULT_PLUGIN_PANEL_WIDTH}px`)
    expect(fallback['--thumb-src-h']).toBe('293px')
    const clamped = pluginThumbScaleVars(100)
    expect(clamped['--thumb-src-w']).toBe(`${MIN_PLUGIN_PANEL_WIDTH}px`)
    expect(clamped['--thumb-src-h']).toBe('180px')
    expect(clamped['--thumb-scale']).toBe('1')
  })
})

describe('hostPluginColumnModel pluginShowIcon', () => {
  it('shows the desktop icon only when collapsed with no visible tab or closed to icon', () => {
    expect(pluginShowIcon(false, 0, false)).toBe(true)
    expect(pluginShowIcon(false, 0, true)).toBe(true)
    expect(pluginShowIcon(false, 2, true)).toBe(true)
    expect(pluginShowIcon(false, 2, false)).toBe(false)
    expect(pluginShowIcon(true, 0, true)).toBe(false)
    expect(pluginShowIcon(true, 2, false)).toBe(false)
  })
})

describe('hostPluginColumnModel mounted tabs and shelf keys', () => {
  const layout: HostTabLayout = {
    ...EMPTY_LAYOUT,
    tabs: [tab('main-a', 'plugin:a')],
    tabsByBot: {
      bot1: { tabs: [tab('other-b', 'plugin:b'), tab('other-c', 'plugin:c')], activePluginKey: '', pluginPanelOpen: false },
    },
  }

  it('collects current shelf tab keys', () => {
    expect([...shelfTabKeySet(layout)]).toEqual(['main-a'])
  })

  it('mounts current shelf tabs plus visited tabs from other shelves only', () => {
    const mounted = mountedPluginTabsFor(layout, 'main-a', new Set(['other-b']))
    expect(mounted.map((row) => row.key).sort()).toEqual(['main-a', 'other-b'])
  })
})
