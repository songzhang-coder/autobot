/**
 * 右侧插件列的状态 hook（P49-B 从 AutoAIHostApp 抽出）：
 * 缩略窗比例、最大化/收起、跨助手常驻页签挂载集合、页签渲染快照 ref。
 */
import { useEffect, useMemo, useRef, useState } from 'react'
import type { PluginViewContribution } from '@/features/plugins/contributionHost'
import type { ContentContext } from './contentFetch'
import { DEFAULT_PLUGIN_PANEL_WIDTH, type HostTabLayout } from './hostContentTabs'
import {
  mountedPluginTabsFor,
  pluginShowIcon,
  pluginThumbScaleVars,
  shelfTabKeySet,
} from './hostPluginColumnModel'

export function useHostPluginTabs(layout: HostTabLayout) {
  const [pluginMaximized, setPluginMaximized] = useState(false)
  /** 收起缩略窗后回到小电脑图标；页签仍保留，再点图标即展开。 */
  const [pluginCollapsedToIcon, setPluginCollapsedToIcon] = useState(false)
  /** 收起态缩略：源宽高（真实面板尺寸）与等比例 scale，写入 CSS 变量。 */
  const [thumbScaleVars, setThumbScaleVars] = useState<Record<string, string>>(() =>
    pluginThumbScaleVars(DEFAULT_PLUGIN_PANEL_WIDTH),
  )
  /** 本次页面生命周期里显示过的插件页签；显示过才挂载 iframe，之后跨 bot 常驻以保留页内状态。 */
  const [visitedPluginTabKeys, setVisitedPluginTabKeys] = useState<ReadonlySet<string>>(
    () => new Set(),
  )

  // 插件页签按当前助手分架；页签条只展示该 bot 的架子。
  const pluginTabs = layout.tabs
  const pluginPanelOpen = layout.pluginPanelOpen
  /** 收起且无页签，或用户从缩略窗关闭后：右上角小电脑图标。 */
  const showPluginIcon = pluginShowIcon(
    pluginPanelOpen,
    pluginTabs.length,
    pluginCollapsedToIcon,
  )
  /** 当前激活的插件页签 key（展开与收起缩略窗共用）。 */
  const focusedPluginTabKey = String(layout.activePluginKey || '').trim()

  useEffect(() => {
    if (pluginPanelOpen) setPluginCollapsedToIcon(false)
  }, [pluginPanelOpen])

  // 收起态：源视口固定 16:9（与缩略窗同比例），页签有完整渲染区域，再等比例 scale。
  useEffect(() => {
    if (pluginPanelOpen) return
    setThumbScaleVars(pluginThumbScaleVars(layout.pluginPanelWidth))
  }, [pluginPanelOpen, layout.pluginPanelWidth])

  useEffect(() => {
    if (!focusedPluginTabKey) return
    setVisitedPluginTabKeys((prev) =>
      prev.has(focusedPluginTabKey) ? prev : new Set(prev).add(focusedPluginTabKey),
    )
  }, [focusedPluginTabKey])

  /** 需要挂载的插件页签：当前架子 + 其它架子里已访问过的（切回不重挂）。 */
  const mountedPluginTabs = useMemo(
    () => mountedPluginTabsFor(layout, focusedPluginTabKey, visitedPluginTabKeys),
    [layout, focusedPluginTabKey, visitedPluginTabKeys],
  )
  /** 当前助手架子里的页签 key；不在其中的已挂载页签属于其它助手，渲染入参冻结在离开时的状态。 */
  const shelfTabKeys = useMemo(() => shelfTabKeySet(layout), [layout.tabs])
  /** 各插件页签最近一次随所属助手渲染的 view / ctx；切到其它助手后沿用，切回时 iframe 原样续用。 */
  const pluginPaneSnapRef = useRef(
    new Map<
      string,
      {
        view: PluginViewContribution
        ctx: ContentContext
        chatSid: string
        deviceReady: boolean
      }
    >(),
  )

  return {
    pluginMaximized,
    setPluginMaximized,
    pluginCollapsedToIcon,
    setPluginCollapsedToIcon,
    thumbScaleVars,
    pluginTabs,
    pluginPanelOpen,
    focusedPluginTabKey,
    showPluginIcon,
    mountedPluginTabs,
    shelfTabKeys,
    pluginPaneSnapRef,
  }
}
