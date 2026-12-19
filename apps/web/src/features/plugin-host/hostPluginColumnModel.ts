/**
 * 右侧插件列的展示模型（P49-B 从 AutoAIHostApp 抽出）：
 * 缩略窗比例、桌面图标显隐、跨助手常驻页签挂载集合。纯函数，便于单测。
 */
import {
  DEFAULT_PLUGIN_PANEL_WIDTH,
  MIN_PLUGIN_PANEL_WIDTH,
  pluginCollapsedChrome,
  tabsForMount,
  type HostTab,
  type HostTabLayout,
} from './hostContentTabs'

/** 收起态缩略窗宽度（16:9 源视口按此宽度等比缩放）。 */
export const PLUGIN_THUMB_WIDTH = 320

/** 收起态缩略：源宽高（真实面板尺寸，16:9）与等比例 scale，写入 CSS 变量。 */
export function pluginThumbScaleVars(panelWidth: number | undefined): Record<string, string> {
  const srcW = Math.max(MIN_PLUGIN_PANEL_WIDTH, panelWidth || DEFAULT_PLUGIN_PANEL_WIDTH)
  const srcH = Math.round((srcW * 9) / 16)
  return {
    '--thumb-src-w': `${srcW}px`,
    '--thumb-src-h': `${srcH}px`,
    '--thumb-scale': String(PLUGIN_THUMB_WIDTH / srcW),
  }
}

/** 收起且无页签，或用户从缩略窗关闭后：右上角小电脑图标。 */
export function pluginShowIcon(
  panelOpen: boolean,
  tabCount: number,
  collapsedToIcon: boolean,
): boolean {
  return !panelOpen && pluginCollapsedChrome(tabCount, collapsedToIcon) === 'icon'
}

/** 需要挂载的插件页签：当前架子 + 其它架子里已访问过的（切回不重挂）。 */
export function mountedPluginTabsFor(
  layout: HostTabLayout,
  focusedKey: string,
  visitedKeys: ReadonlySet<string>,
): HostTab[] {
  return tabsForMount(layout, visitedKeys).filter(
    (tab) => tab.key === focusedKey || visitedKeys.has(tab.key),
  )
}

/** 当前助手架子里的页签 key；不在其中的已挂载页签属于其它助手。 */
export function shelfTabKeySet(layout: HostTabLayout): Set<string> {
  return new Set(layout.tabs.map((tab) => tab.key))
}
