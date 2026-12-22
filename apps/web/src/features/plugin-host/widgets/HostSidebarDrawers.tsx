import type { MutableRefObject } from 'react'
import type { ContentContext } from '../contentFetch'
import type { HostChatState } from './HostChat'
import {
  HOST_BOT_DRAWER_ID,
  useHostBotList,
  type HostBotEditHandle,
  type HostBotSettingsOpen,
  type HostBotsChange,
} from './HostBotList'

type HostSidebarDrawersProps = {
  chat: HostChatState
  ctx: ContentContext
  onActivateBot?: (sessionId: string) => void
  onBotsChange?: (state: HostBotsChange) => void
  botEditRef?: MutableRefObject<HostBotEditHandle | null>
  onSessionArchived?: (sessionId: string) => void
  onOpenBotSettingsTab?: (info: HostBotSettingsOpen) => void
  onCloseBotSettingsTab?: () => void
}

/** 左栏助手头像轨（无「助手」标题；新建入口在列表末尾）。工作环境管理在插件设置 → 远控。 */
export function HostSidebarDrawers({
  chat,
  ctx,
  onActivateBot,
  onBotsChange,
  botEditRef,
  onSessionArchived,
  onOpenBotSettingsTab,
  onCloseBotSettingsTab,
}: HostSidebarDrawersProps) {
  const currentSessionId = ctx.sessionId || chat.sessionId
  const bots = useHostBotList({
    userId: chat.user,
    loggedIn: chat.loggedIn,
    currentSessionId,
    onActivateBot,
    onBotsChange,
    onSessionArchived,
    onOpenSettingsTab: onOpenBotSettingsTab,
    onCloseSettingsTab: onCloseBotSettingsTab,
  })

  if (botEditRef) {
    botEditRef.current = {
            openCreate: bots.openCreate,
      openTemplates: bots.openTemplates,
      openDuty: bots.openDuty,
      openBot: bots.openBot,
      openSettings: bots.openSettings,
      closeSettings: bots.closeSettings,
      refreshBot: bots.refreshBot,
    }
  }

  return (
    <>
      <section
        className="host-drawer is-expanded is-pinned host-bot-drawer"
        data-drawer-id={HOST_BOT_DRAWER_ID}
      >
        <div className="host-drawer-body">{bots.body}</div>
      </section>
      {bots.settingsModal}
    </>
  )
}
