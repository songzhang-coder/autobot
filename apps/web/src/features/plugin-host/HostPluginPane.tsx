import type { MutableRefObject, ReactNode } from 'react'
import { useToast } from '@/shared/ui'
import type { ContextUsage } from '@/features/chat/contextUsage'
import type { PluginViewContribution } from '@/features/plugins/contributionHost'
import { findSessionOwnerBot, isBotMigratingForSession } from './hostSessionOwner'
import { patchSessionEnv } from './sessionEnv'
import { emptyBucket, selectedWorkspaceId, type SessionBucket } from './autoAIHostAppModel'
import { pluginSessionEnvWriteFailureText } from './sessionEnvFailureText'
import type { ContentContext } from './contentFetch'
import type { HostTab } from './hostContentTabs'
import { botTasksOf, type BotListItem } from './botListApi'
import { HELP_TAB_TYPE_ID, HostHelpPanel } from '@/features/help/HostHelpPanel'
import { HostLongTasksPanel } from './widgets/HostLongTasks'
import { HostContextPanel } from './widgets/HostContextUsage'
import { CONTEXT_USAGE_TAB_TYPE_ID, LONG_TASKS_TAB_TYPE_ID } from './widgets/HostMetaTabs'
import {
  HostVoiceCallPanel,
  sessionIdFromVoiceCallType,
} from './widgets/HostVoiceCall'
import { HostSessionDetailPanel, sessionIdFromDetailType } from './widgets/HostSessionDetailTab'
import { HostSessionChangesPanel, sessionIdFromChangesType } from './widgets/HostSessionChangesTab'
import { PluginEmbedHost } from './widgets/PluginEmbedHost'
import { pluginSessionEnvUnavailableText } from './pluginSessionEnvUnavailableText'

/** 各插件页签最近一次随所属助手渲染的 view / ctx；切到其它助手后沿用，切回时 iframe 原样续用。 */
export type PluginPaneSnapshot = {
  view: PluginViewContribution
  ctx: ContentContext
  chatSid: string
  deviceReady: boolean
}

export type HostPluginPaneProps = {
  tab: HostTab
  /** 当前激活页签 key（属于当前助手架子）；未选中时为 undefined。 */
  activeKey: string | undefined
  /** 当前聊天主会话（各页签 ctx 的默认会话）。 */
  chatSid: string
  buckets: Record<string, SessionBucket>
  /** 当前登录用户；未登录时为空。 */
  userId: string | undefined
  bots: BotListItem[]
  migratingBotId: string
  views: PluginViewContribution[]
  /** 当前助手架子里的页签 key；不在其中的页签沿用离开时的快照。 */
  shelfTabKeys: Set<string>
  paneSnapRef: MutableRefObject<Map<string, PluginPaneSnapshot>>
  contextUsage: ContextUsage | null
  pickWorkspacePage: ReactNode
  onOpenSessionDetail: (sessionId: string, title: string) => void
  onOpenSessionChanges: (sessionId: string, title: string) => void
  /** 插件写会话环境成功后，把新 env 合并回宿主 buckets。 */
  onEnvPatched: (sessionId: string, env: Record<string, string>) => void
}

/**
 * 单个插件页签的内容渲染（P38-B 从 AutoAIHostApp 抽出）。
 * 职责：按页签类型选内置面板 / 插件 iframe；插件 iframe 用快照冻结其它助手的 view/ctx。
 */
export function HostPluginPane(props: HostPluginPaneProps) {
  const {
    tab,
    activeKey,
    chatSid,
    buckets,
    userId,
    bots,
    migratingBotId,
    views,
    shelfTabKeys,
    paneSnapRef,
    contextUsage,
    pickWorkspacePage,
    onOpenSessionDetail,
    onOpenSessionChanges,
    onEnvPatched,
  } = props
  const toast = useToast()
  const bucket = chatSid ? buckets[chatSid] || emptyBucket() : emptyBucket()
  const tabDevice = String(tab.workspaceDevice || '').trim()
  const tabDeviceLabel = String(tab.workspaceDeviceLabel || '').trim()
  let baseEnv: Record<string, string> = { ...bucket.env }
  if (tabDevice) {
    baseEnv = {
      ...baseEnv,
      WS_WORKSPACE_DEVICE: tabDevice,
      ...(tabDeviceLabel ? { WS_WORKSPACE_DEVICE_LABEL: tabDeviceLabel } : {}),
    }
  }
  const ctx: ContentContext = {
    userId,
    sessionId: chatSid,
    env: baseEnv,
  }
  const focused = tab.key === activeKey
  const paneClass = 'host-view-pane host-view-pane-plugin' + (focused ? ' is-active' : '')

  if (tab.typeId === HELP_TAB_TYPE_ID) {
    return (
      <div key={tab.key} className={paneClass}>
        <HostHelpPanel active={focused} />
      </div>
    )
  }
  if (tab.typeId === LONG_TASKS_TAB_TYPE_ID) {
    const ownerBot = findSessionOwnerBot(bots, chatSid)
    return (
      <div key={tab.key} className={paneClass}>
        <HostLongTasksPanel
          tasks={botTasksOf(ownerBot)}
          onOpenDetail={(task) => {
            onOpenSessionDetail(task.sessionId, task.title || '长任务')
          }}
          onOpenChanges={(task) => {
            onOpenSessionChanges(task.sessionId, task.title || '长任务')
          }}
        />
      </div>
    )
  }
  if (tab.typeId === CONTEXT_USAGE_TAB_TYPE_ID) {
    return (
      <div key={tab.key} className={paneClass}>
        <HostContextPanel sessionId={chatSid || ''} usage={contextUsage} />
      </div>
    )
  }
  const voiceCallSid = sessionIdFromVoiceCallType(tab.typeId)
  if (voiceCallSid) {
    const callMigrating = isBotMigratingForSession(bots, migratingBotId, voiceCallSid)
    return (
      <div key={tab.key} className={paneClass}>
        <HostVoiceCallPanel sessionId={voiceCallSid} migrating={callMigrating} />
      </div>
    )
  }
  const detailSid = sessionIdFromDetailType(tab.typeId)
  if (detailSid) {
    const detailMigrating = isBotMigratingForSession(bots, migratingBotId, detailSid)
    return (
      <div key={tab.key} className={paneClass}>
        <HostSessionDetailPanel
          sessionId={detailSid}
          migrating={detailMigrating}
          showComposer={detailSid !== chatSid}
          title={tab.title}
        />
      </div>
    )
  }
  const changesSid = sessionIdFromChangesType(tab.typeId)
  if (changesSid) {
    return (
      <div key={tab.key} className={paneClass}>
        <HostSessionChangesPanel sessionId={changesSid} title={tab.title} />
      </div>
    )
  }
  // 按 bot 分架：已访问页签跨 bot 常驻。当前助手的页签随会话刷新 ctx；
  // 其它助手的页签沿用离开时的 view / ctx，iframe 与页内状态原样保留。
  const snaps = paneSnapRef.current
  const liveView = shelfTabKeys.has(tab.key)
    ? views.find((row) => row.plugin + ':' + row.id === tab.typeId)
    : undefined
  if (liveView) {
    snaps.set(tab.key, {
      view: liveView,
      ctx,
      chatSid,
      deviceReady: !!selectedWorkspaceId(baseEnv.WS_WORKSPACE_DEVICE),
    })
  }
  const pane = snaps.get(tab.key)
  if (!pane) return null
  const { view, deviceReady } = pane
  return (
    <div key={tab.key} className={paneClass}>
      {!deviceReady ? (
        pickWorkspacePage
      ) : (
        <PluginEmbedHost
          tabKey={tab.key}
          view={view}
          ctx={pane.ctx}
          active={focused}
          callView={view.id}
          onEnvPatch={async (patch, caller) => {
            const next: Record<string, string> = {}
            for (const [key, raw] of Object.entries(patch || {})) {
              next[key] = String(raw || '').trim()
            }
            if (!Object.keys(next).length) return
            const paneSid = pane.chatSid
            if (!paneSid) {
              toast.error(pluginSessionEnvUnavailableText())
              throw new Error('no session for env.set')
            }
            try {
              await patchSessionEnv(paneSid, next, caller)
            } catch (error) {
              toast.error(pluginSessionEnvWriteFailureText(caller, error))
              throw error
            }
            onEnvPatched(paneSid, next)
          }}
        />
      )}
    </div>
  )
}
