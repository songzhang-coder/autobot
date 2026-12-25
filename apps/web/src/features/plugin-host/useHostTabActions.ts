/**
 * 宿主页签动作 hook（P107-B 从 AutoAIHostApp 抽出）：
 * 页签开关/切换、内置页签与帮助、会话执行/变更/通话页签、远控页签与设置入口。
 * 行为与抽取前逐行一致；纯判断走 autoAIHostAppModel。
 */
import { useCallback, useEffect, type MutableRefObject } from 'react'
import type { PluginViewContribution } from '@/features/plugins/contributionHost'
import { HELP_TAB_TYPE } from '@/features/help/HostHelpPanel'
import {
  activateTab,
  catalogFromViews,
  closeTab,
  findTabType,
  openOrFocusTab,
  viewTypeId,
  type HostTab,
  type HostTabLayout,
  type HostTabType,
} from './hostContentTabs'
import { builtinTabActive, hostEntryView } from './autoAIHostAppModel'
import { setOpenPluginViewHandler } from './openPluginView'
import { remoteOpenFailureText } from './remoteOpenFailureText'
import { registerWorkspaceHostBridge, requestPluginSettingsFocus } from './workspaceHostBridge'
import { consumePluginSettingsFocus } from './workspaceHostBridge'
import type { HostBotEditHandle, HostBotSettingsOpen } from './widgets/HostBotList'
import { BOT_SETTINGS_TAB_TYPE_ID } from './widgets/HostBotSettingsModal'
import { sessionDetailTabType } from './widgets/HostSessionDetailTab'
import { sessionChangesTabType } from './widgets/HostSessionChangesTab'
import { getVoiceCallSnapshot, startVoiceCallFor } from './bot-timeline/voiceCallController'
import { voiceCallTabType } from './widgets/HostVoiceCall'

/** 与 useToast() 返回值结构相同的提示接口（避免跨层依赖 Toast 内部类型）。 */
export type HostTabToast = {
  info: (msg: string) => void
  success: (msg: string) => void
  warn: (msg: string) => void
  error: (msg: string) => void
}

export type HostTabActionsDeps = {
  layoutRef: MutableRefObject<HostTabLayout>
  layout: HostTabLayout
  pluginTabs: HostTab[]
  catalog: HostTabType[]
  catalogRef: MutableRefObject<HostTabType[]>
  views: PluginViewContribution[]
  viewsRef: MutableRefObject<PluginViewContribution[]>
  commitLayout: (next: HostTabLayout) => void
  toast: HostTabToast
  botEditRef: MutableRefObject<HostBotEditHandle | null>
}

export function useHostTabActions({
  layoutRef,
  layout,
  pluginTabs,
  catalog,
  catalogRef,
  views,
  viewsRef,
  commitLayout,
  toast,
  botEditRef,
}: HostTabActionsDeps) {
  const handleActivate = useCallback(
    (key: string) => {
      const id = String(key || '').trim()
      commitLayout(activateTab(layoutRef.current, id))
    },
    [commitLayout, layoutRef],
  )

  const handleClose = useCallback(
    (key: string) => {
      const id = String(key || '').trim()
      const tab = layoutRef.current.tabs.find((row) => row.key === id)
      if (tab?.typeId === BOT_SETTINGS_TAB_TYPE_ID) {
        botEditRef.current?.closeSettings()
      }
      commitLayout(closeTab(layoutRef.current, id))
    },
    [botEditRef, commitLayout, layoutRef],
  )

  /** 助手设置已改为弹窗；顺带收掉布局里残留的旧页签。 */
  const pruneBotSettingsTab = useCallback(() => {
    const hit = layoutRef.current.tabs.find((row) => row.typeId === BOT_SETTINGS_TAB_TYPE_ID)
    if (!hit) return
    commitLayout(closeTab(layoutRef.current, hit.key))
  }, [commitLayout, layoutRef])

  const openBotSettingsTab = useCallback(
    (_info: HostBotSettingsOpen) => {
      pruneBotSettingsTab()
    },
    [pruneBotSettingsTab],
  )

  const closeBotSettingsTab = pruneBotSettingsTab

  const handleAdd = useCallback(
    (typeId: string) => {
      const type = findTabType(catalog, typeId)
      if (!type) return
      commitLayout(openOrFocusTab(layoutRef.current, type).layout)
    },
    [catalog, commitLayout, layoutRef],
  )

  /** 本窗口手势：打开或聚焦 plugin:view 页签（不经 plugin.call）。 */
  const bringPluginViewFront = useCallback(
    (plugin: string, view: string) => {
      const type = findTabType(catalogRef.current, viewTypeId(plugin, view))
      if (!type) return
      commitLayout(openOrFocusTab(layoutRef.current, type).layout)
    },
    [catalogRef, commitLayout, layoutRef],
  )

  useEffect(() => {
    setOpenPluginViewHandler(bringPluginViewFront)
    return () => setOpenPluginViewHandler(null)
  }, [bringPluginViewFront])

  /**
   * 打开当前会话所属助手的设置。focusPlugin 时滚到该插件配置。
   */
  const openPluginManager = useCallback(
    (focusPlugin?: string) => {
      const focus = String(focusPlugin || '').trim() || consumePluginSettingsFocus()
      if (focus) requestPluginSettingsFocus(focus)
      let next = layoutRef.current
      for (const tab of next.tabs) {
        if (tab.typeId === 'plugin:manager' || tab.typeId.endsWith(':manager')) {
          const view = viewsRef.current.find((row) => row.plugin + ':' + row.id === tab.typeId)
          if (view?.hostEntry === 'settings' || tab.typeId === 'plugin:manager') {
            next = closeTab(next, tab.key)
          }
        }
      }
      if (next !== layoutRef.current) commitLayout(next)
      botEditRef.current?.openSettings(focus)
    },
    [botEditRef, commitLayout, layoutRef, viewsRef],
  )

  /** 打开宿主内置帮助页签（文档 + 反馈）。 */
  const openHelp = useCallback(() => {
    commitLayout(openOrFocusTab(layoutRef.current, HELP_TAB_TYPE).layout)
  }, [commitLayout, layoutRef])

  /**
   * 打开或聚焦内置插件页签；已是当前活跃页签且面板展开时再点一次则关闭。
   */
  const openOrToggleBuiltinTab = useCallback(
    (type: HostTabType, title?: string) => {
      const cur = layoutRef.current
      const hit = cur.tabs.find((tab) => tab.typeId === type.id)
      if (hit && cur.pluginPanelOpen && cur.activePluginKey === hit.key) {
        commitLayout(closeTab(cur, hit.key))
        return
      }
      const label = String(title || type.title || '').trim() || type.title
      commitLayout(openOrFocusTab(cur, type, label).layout)
    },
    [commitLayout, layoutRef],
  )

  /** 当前活跃插件页签是否为给定 typeId。 */
  const isBuiltinTabActive = useCallback(
    (typeId: string) => builtinTabActive(layout, pluginTabs, typeId),
    [layout, pluginTabs],
  )

  /**
   * 打开或聚焦某会话的「执行」页签（状态 / 点开长任务同一套）。
   * 已是当前活跃执行页签且面板展开时再点一次则关闭。
   */
  const openSessionDetail = useCallback(
    (sessionId: string, title?: string, opts?: { toggle?: boolean }) => {
      const sid = String(sessionId || '').trim()
      if (!sid) return
      const type = sessionDetailTabType(sid, title)
      if (opts?.toggle) {
        openOrToggleBuiltinTab(type, type.title)
        return
      }
      commitLayout(openOrFocusTab(layoutRef.current, type, type.title).layout)
    },
    [commitLayout, layoutRef, openOrToggleBuiltinTab],
  )

  /** 打开或聚焦某会话的「变更」页签（文件变更列表）。 */
  const openSessionChanges = useCallback(
    (sessionId: string, title?: string) => {
      const sid = String(sessionId || '').trim()
      if (!sid) return
      const type = sessionChangesTabType(sid, title)
      commitLayout(openOrFocusTab(layoutRef.current, type, type.title).layout)
    },
    [commitLayout, layoutRef],
  )

  /** 打开通话页签；未接通时自动接通。通话中再点可收起页签。 */
  const openVoiceCall = useCallback(
    (sessionId: string, opts?: { toggle?: boolean }) => {
      const sid = String(sessionId || '').trim()
      if (!sid) return
      const type = voiceCallTabType(sid)
      const snap = getVoiceCallSnapshot(sid)
      const busy = snap.status === 'live' || snap.status === 'connecting'
      if (!busy) void startVoiceCallFor(sid)
      if (opts?.toggle && busy) {
        openOrToggleBuiltinTab(type, type.title)
        return
      }
      commitLayout(openOrFocusTab(layoutRef.current, type, type.title).layout)
    },
    [commitLayout, layoutRef, openOrToggleBuiltinTab],
  )

  /** 为指定终端新开远控页签（页签级覆盖设备；当前架子内复用 type+device）。 */
  const openRemoteFromTerminal = useCallback(
    (terminalId: string, displayName: string) => {
      try {
        const device = String(terminalId || '').trim()
        if (!device) throw new Error('工作环境 id 为空')
        const entry = hostEntryView(views, 'remote')
        const type = findTabType(catalogFromViews([entry]), viewTypeId(entry.plugin, entry.id))
        if (!type) throw new Error('远控页签未就绪')
        const label = String(displayName || '').trim() || device
        commitLayout(
          openOrFocusTab(layoutRef.current, type, '远控 · ' + label, {
            workspaceDevice: device,
            workspaceDeviceLabel: label,
          }).layout,
        )
      } catch (err) {
        toast.error(remoteOpenFailureText(err))
      }
    },
    [commitLayout, layoutRef, toast, views],
  )

  useEffect(() => {
    return registerWorkspaceHostBridge({
      openRemote: openRemoteFromTerminal,
    })
  }, [openRemoteFromTerminal])

  return {
    handleActivate,
    handleClose,
    pruneBotSettingsTab,
    openBotSettingsTab,
    closeBotSettingsTab,
    handleAdd,
    bringPluginViewFront,
    openPluginManager,
    openHelp,
    openOrToggleBuiltinTab,
    isBuiltinTabActive,
    openSessionDetail,
    openSessionChanges,
    openVoiceCall,
    openRemoteFromTerminal,
  }
}
