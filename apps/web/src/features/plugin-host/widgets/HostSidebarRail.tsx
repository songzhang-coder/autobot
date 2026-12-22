import type { MutableRefObject } from 'react'
import { AutoaiDockMark } from '@/shared/AutoaiDockMark'
import { Codicon, DS_ICON_MD, IconButton } from '@/shared/ui'
import { postNative } from '../native'
import type { ContentContext } from '../contentFetch'
import type { HostChatState } from './HostChat'
import type { HostBotEditHandle, HostBotsChange, HostBotSettingsOpen } from './HostBotList'
import { HostSidebarDrawers } from './HostSidebarDrawers'
import { HostArchivedSessionsButton } from './HostSessionArchiveControls'

export type HostSidebarRailProps = {
  nativeHost: boolean
  collapsedWidth: number
  chat: HostChatState
  ctx: ContentContext
  onActivateBot?: (sessionId: string) => void
  onBotsChange?: (state: HostBotsChange) => void
  botEditRef?: MutableRefObject<HostBotEditHandle | null>
  onSessionArchived?: (sessionId: string) => void
  onSessionRestored?: (sessionId: string) => void
  onOpenBotSettingsTab?: (info: HostBotSettingsOpen) => void
  onCloseBotSettingsTab?: () => void
  onOpenModelSettings: () => void
  onOpenNodesSettings?: () => void
  onOpenMemorySettings?: () => void
  onOpenTaskHistory?: () => void
  onOpenHelp: () => void
}

/** 左侧窄栏：品牌标 + 助手头像轨（HostSidebarDrawers） + 底部「模型设置 / 帮助 / 退出登录」。 */
export function HostSidebarRail({
  nativeHost,
  collapsedWidth,
  chat,
  ctx,
  onActivateBot,
  onBotsChange,
  botEditRef,
  onSessionArchived,
  onSessionRestored,
  onOpenBotSettingsTab,
  onCloseBotSettingsTab,
  onOpenModelSettings,
  onOpenNodesSettings,
  onOpenMemorySettings,
  onOpenTaskHistory,
  onOpenHelp,
}: HostSidebarRailProps) {
  return (
    <aside
      className="autoai-host-left host-sidebar-menu is-rail-collapsed"
      style={{ width: collapsedWidth }}
    >
      <div className="host-sidebar-head" data-window-drag>
        <div className="host-sidebar-brand-row">
          {nativeHost ? (
            <span className="host-sidebar-rail-mark" aria-hidden>
              <AutoaiDockMark className="host-sidebar-rail-logo" size={36} />
            </span>
          ) : (
            <a className="host-sidebar-rail-mark" href="/" title="工作台">
              <AutoaiDockMark className="host-sidebar-rail-logo" size={36} />
            </a>
          )}
        </div>
      </div>
      <div className="host-sidebar-main">
        <HostSidebarDrawers
          chat={chat}
          ctx={ctx}
          onActivateBot={onActivateBot}
          onBotsChange={onBotsChange}
          botEditRef={botEditRef}
          onSessionArchived={onSessionArchived}
          onOpenBotSettingsTab={onOpenBotSettingsTab}
          onCloseBotSettingsTab={onCloseBotSettingsTab}
        />
      </div>
      <div className="host-sidebar-foot">
        <div className="host-sidebar-foot-actions">
          <HostArchivedSessionsButton onRestored={onSessionRestored} />
          <IconButton
            className="host-sidebar-foot-btn"
            label="模型设置"
            title="模型设置"
            tooltipPlacement="right"
            onClick={onOpenModelSettings}
          >
            <Codicon name="settings-gear" size={DS_ICON_MD} />
          </IconButton>
          {onOpenNodesSettings ? (
            <IconButton
              className="host-sidebar-foot-btn"
              label="Runtime 节点"
              title="Runtime 节点"
              tooltipPlacement="right"
              onClick={onOpenNodesSettings}
            >
              <Codicon name="server-process" size={DS_ICON_MD} />
            </IconButton>
          ) : null}
          {onOpenTaskHistory ? (
            <IconButton
              className="host-sidebar-foot-btn"
              label="任务历史"
              title="任务历史"
              tooltipPlacement="right"
              onClick={onOpenTaskHistory}
            >
              <Codicon name="history" size={DS_ICON_MD} />
            </IconButton>
          ) : null}
          {onOpenMemorySettings ? (
            <IconButton
              className="host-sidebar-foot-btn"
              label="助手记忆"
              title="助手记忆"
              tooltipPlacement="right"
              onClick={onOpenMemorySettings}
            >
              <Codicon name="database" size={DS_ICON_MD} />
            </IconButton>
          ) : null}
          <IconButton
            className="host-sidebar-foot-btn"
            label="帮助"
            title="帮助"
            tooltipPlacement="right"
            onClick={onOpenHelp}
          >
            <Codicon name="question" size={DS_ICON_MD} />
          </IconButton>
          <IconButton
            className="host-sidebar-foot-btn"
            label="退出登录"
            title="退出登录"
            tooltipPlacement="right"
            onClick={() => postNative({ type: 'logout' })}
          >
            <Codicon name="sign-out" size={DS_ICON_MD} />
          </IconButton>
        </div>
      </div>
    </aside>
  )
}
