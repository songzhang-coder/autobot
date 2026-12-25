/** 助手设置弹窗的状态/目录/搜索/滚动定位 hook（P108-1 从 HostBotSettingsModal 抽出）。
 *
 * 所有 hook 都在这里无条件按固定顺序调用（无提前 return），
 * 弹窗组件本身也不在任何 return 之后调用 hook，避免 hook 数量随渲染变化（React #310）。
 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { setPluginRequestScope } from '@/features/plugins/contributionHost'
import type { BotPluginTocItem, BotSettingsTab } from '@/features/plugin-center/BotPluginSections'
import { useBotSettingsSearch } from './useBotSettingsSearch'
import {
  BASE_TOC,
  buildSettingsCatalog,
  noSettingsSearchHits,
  sectionHasVisibleHit,
  settingHasVisibleHit,
  settingsTocFor,
  visibleSettingIdsFor,
  type SettingHit,
} from './botSettingsModel'
import {
  activeSettingsSectionId,
  settingsCategoryLabel,
  type HostBotModalMode,
} from './botSettingsModalModel'

export type UseBotSettingsModalOptions = {
  open: boolean
  mode: HostBotModalMode
  botId?: string
  focusPlugin?: string
  focusSeq?: number
  workspaceDevice: string
  currentWorkspaceDevice: string
}

export function useBotSettingsModal({
  open,
  mode,
  botId = '',
  focusPlugin = '',
  focusSeq = 0,
  workspaceDevice,
  currentWorkspaceDevice,
}: UseBotSettingsModalOptions) {
  const scroller = useRef<HTMLDivElement | null>(null)
  const anchors = useRef(new Map<string, HTMLElement>())
  const [active, setActive] = useState<string>(BASE_TOC[0].id)
  const [extraToc, setExtraToc] = useState<BotPluginTocItem[]>([])
  const [tab, setTab] = useState<BotSettingsTab>('bot')
  const [pendingCount, setPendingCount] = useState(0)
  const [jumpPlugin, setJumpPlugin] = useState('')
  const [jumpSeq, setJumpSeq] = useState(0)
  const { query, setQuery, searchRef } = useBotSettingsSearch(open)
  const toc = settingsTocFor(botId, tab, extraToc)
  const category = settingsCategoryLabel(mode)
  const q = query.trim().toLowerCase()

  const settingsCatalog = useMemo<SettingHit[]>(() => buildSettingsCatalog(mode), [mode])

  const visibleSettingIds = useMemo(
    () => visibleSettingIdsFor(settingsCatalog, query),
    [query, settingsCatalog],
  )

  const sectionVisible = useCallback(
    (id: string) => sectionHasVisibleHit(id, extraToc, settingsCatalog, visibleSettingIds),
    [extraToc, settingsCatalog, visibleSettingIds],
  )

  const settingVisible = useCallback(
    (id: string) => settingHasVisibleHit(id, visibleSettingIds),
    [visibleSettingIds],
  )

  const scrollTo = useCallback((id: string) => {
    const box = scroller.current
    const el = anchors.current.get(id)
    if (!box || !el) return
    box.scrollTo({ top: el.offsetTop, behavior: 'smooth' })
    setActive(id)
  }, [])

  const onScroll = useCallback(() => {
    const box = scroller.current
    if (!box) return
    setActive(
      activeSettingsSectionId(
        toc,
        sectionVisible,
        (id) => anchors.current.get(id)?.offsetTop,
        box.scrollTop,
        BASE_TOC[0].id,
      ),
    )
  }, [sectionVisible, toc])

  useEffect(() => {
    onScroll()
  }, [onScroll, visibleSettingIds])

  const setAnchor = useCallback(
    (id: string) => (el: HTMLElement | null) => {
      if (el) anchors.current.set(id, el)
      else anchors.current.delete(id)
    },
    [],
  )

  const botTab = !botId || tab === 'bot'
  const pluginTab = tab === 'plugins'
  const directory = botTab || pluginTab
  const noHits = noSettingsSearchHits(query, botTab, pluginTab, visibleSettingIds, extraToc.length)

  if (open && botId) setPluginRequestScope(botId, workspaceDevice || currentWorkspaceDevice)
  else setPluginRequestScope('', '')
  useEffect(() => () => setPluginRequestScope('', ''), [])

  useEffect(() => {
    if (botId) return
    setExtraToc([])
    setTab('bot')
  }, [botId])

  useEffect(() => {
    if (!focusPlugin) return
    setTab('plugins')
  }, [focusPlugin, focusSeq])

  const openPluginSettings = useCallback((plugin: string) => {
    setJumpPlugin(plugin)
    setJumpSeq((n) => n + 1)
    setTab('plugins')
  }, [])

  return {
    scroller,
    anchors,
    active,
    setActive,
    extraToc,
    setExtraToc,
    tab,
    setTab,
    pendingCount,
    setPendingCount,
    jumpPlugin,
    jumpSeq,
    query,
    setQuery,
    searchRef,
    toc,
    category,
    q,
    sectionVisible,
    settingVisible,
    scrollTo,
    onScroll,
    setAnchor,
    openPluginSettings,
    botTab,
    pluginTab,
    directory,
    noHits,
  }
}
