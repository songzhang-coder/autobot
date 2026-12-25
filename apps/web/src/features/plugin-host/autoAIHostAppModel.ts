import type { PluginViewContribution } from '@/features/plugins/contributionHost'
import type { AuthUser } from '@/shared/types'
import { botDutyOf, botPaused, botSessionIdOf, type BotListItem } from './botListApi'
import {
  HOST_COLUMN_RESIZER_WIDTH,
  MIN_CHAT_COLUMN_WIDTH,
  MIN_PLUGIN_PANEL_WIDTH,
  type HostTab,
  type HostTabLayout,
} from './hostContentTabs'

/** 每个会话的草稿与本地环境快照（宿主页签挂载用）。 */
export type SessionBucket = {
  draft: string
  env: Record<string, string>
}

export function emptyBucket(): SessionBucket {
  return { draft: '', env: {} }
}

export function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/** 取声明了某宿主入口的唯一视图；没有或多于一个时报错。 */
export function hostEntryView(
  views: PluginViewContribution[],
  entry: NonNullable<PluginViewContribution['hostEntry']>,
): PluginViewContribution {
  const rows = views.filter((row) => row.hostEntry === entry)
  if (!rows.length) throw new Error(`没有已安装插件声明宿主入口 hostEntry=${entry}`)
  if (rows.length > 1) {
    throw new Error(`多个插件声明了宿主入口 hostEntry=${entry}：` + rows.map((row) => row.plugin + ':' + row.id).join('、'))
  }
  return rows[0]
}

export function authIdentity(user: AuthUser): { id: string; name: string } {
  const id = String(user.id || user.user || user.name || '').trim()
  const name = String(user.name || user.user || user.id || '').trim()
  return { id, name: name || id }
}

/** 当前可用的工作环境：会话绑定或本机偏好，跳过历史占位 docker。 */
export function selectedWorkspaceId(...ids: Array<string | undefined>): string {
  for (const raw of ids) {
    const id = String(raw || '').trim()
    if (id && id.toLowerCase() !== 'docker') return id
  }
  return ''
}

export function dutyBrief(item: BotListItem): string {
  if (item.migrating) return '迁移中'
  if (botPaused(item)) return '已暂停'
  return (
    botDutyOf(item)
      .split(/\r?\n/)
      .map((row) => row.trim())
      .find(Boolean) || ''
  )
}

/** 主会话对应的助手（纯函数：可在登录态早期 return 之后调用，不占用 hooks 位）。 */
export function mainBotForSession(bots: BotListItem[], mainSid: string): BotListItem | null {
  const sid = String(mainSid || '').trim()
  if (!sid) return null
  return bots.find((row) => botSessionIdOf(row) === sid) || null
}

/** 插件列动态上限：宿主行宽减去会话列最小宽与分隔条，不低于面板最小宽。 */
export function pluginMaxWidth(rowWidth: number): number {
  return Math.max(
    MIN_PLUGIN_PANEL_WIDTH,
    Math.floor(rowWidth) - MIN_CHAT_COLUMN_WIDTH - HOST_COLUMN_RESIZER_WIDTH,
  )
}

/** 当前活跃插件页签是否为给定内置 typeId（面板展开且 key 匹配）。 */
export function builtinTabActive(
  layout: HostTabLayout,
  pluginTabs: HostTab[],
  typeId: string,
): boolean {
  return (
    layout.pluginPanelOpen &&
    pluginTabs.some((tab) => tab.typeId === typeId && tab.key === layout.activePluginKey)
  )
}

/** 插件列展开（且未最大化）时，在宿主行内预留给侧栏的固定宽度：面板最小宽 + 分隔条。 */
export function sidebarReservedWidth(
  pluginPanelOpen: boolean,
  pluginMaximized: boolean,
): number {
  return pluginPanelOpen && !pluginMaximized
    ? MIN_PLUGIN_PANEL_WIDTH + HOST_COLUMN_RESIZER_WIDTH
    : 0
}
