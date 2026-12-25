/**
 * 助手左栏状态与操作 hook（P104-2 从 HostBotList 抽出）：
 * 原 `HostBotList.tsx` 只做 re-export，导出符号与签名保持不变。
 */
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import {
  botIdForSession,
  botIdOf,
  botListTitle,
  botPaused,
  botSessionIdOf,
  botWorkspaceDeviceLabelOf,
  botWorkspaceDeviceOf,
  createBot,
  deleteBot,
  fetchBot,
  fetchBotList,
  migrateBotWorkspace,
  updateBot,
  type BotListItem,
} from '../botListApi'
import { notifySessionListChanged } from '@/shared/sessionListEvents'
import { chatSessions } from '@/features/chat/session/chatSessions'
import { subscribeBotWakeChanged } from '../botWakeBus'
import { postNative } from '../native'
import { useToast } from '@/shared/ui'
import { HostBotListBody } from './HostBotListBody'
import { botActionFailureText } from './botActionFailureText'
import { botOptionFailureText } from './botOptionFailureText'
import {
  botCreatePayload,
  botFormForItem,
  botSubmitErrorText,
  botUpdatePayload,
  botWorkspaceValidationError,
} from './hostBotSettingsForm'
import {
  applyBotSessionRunning,
  applyBotWakeChanged,
  botsChangeSnapshot,
  dutyTargetBot,
  migrateWorkspaceToastText,
  migratedBotRow,
  replaceBotInList,
  singleWorkspaceDevice,
  workspaceLabelFor,
  type HostBotSettingsOpen,
  type HostBotsChange,
} from './hostBotListState'
import { useHostBotOptions } from './useHostBotOptions'
import { useHostBotSettingsForm } from './useHostBotSettingsForm'
import { HostBotSettingsModal } from './HostBotSettingsModal'

export const HOST_BOT_DRAWER_ID = 'builtin:bots'

export type HostBotEditHandle = {
  openCreate: () => void
  openDuty: () => void
  /** 打开指定助手的设置。focusPlugin 滚到该插件配置。 */
  openBot: (botId: string, focusPlugin?: string) => void
  /** 打开当前会话所属助手的设置。对不上助手时不打开。还没有助手时进入新建。 */
  openSettings: (focusPlugin?: string) => void
  /** 关闭助手设置弹窗并清空表单态。 */
  closeSettings: () => void
  /** 重新拉单个助手（含名下长任务），写回列表。 */
  refreshBot: (id: string) => Promise<BotListItem | null>
}

type UseHostBotListOptions = {
  userId?: string
  loggedIn?: boolean
  currentSessionId?: string
  onActivateBot?: (sessionId: string) => void
  onBotsChange?: (state: HostBotsChange) => void
  onSessionRemoved?: (sessionId: string) => void
  /** 打开助手设置时顺带收掉旧页签（若布局里还有）。 */
  onOpenSettingsTab?: (info: HostBotSettingsOpen) => void
  /** 关闭助手设置时顺带收掉旧页签（若布局里还有）。 */
  onCloseSettingsTab?: () => void
}

export function useHostBotList({
  userId,
  loggedIn,
  currentSessionId,
  onActivateBot,
  onBotsChange,
  onSessionRemoved,
  onOpenSettingsTab,
  onCloseSettingsTab,
}: UseHostBotListOptions) {
  const toast = useToast()
  const [bots, setBots] = useState<BotListItem[]>([])
  const [loading, setLoading] = useState(true)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [settingsFocusPlugin, setSettingsFocusPlugin] = useState('')
  const [settingsFocusSeq, setSettingsFocusSeq] = useState(0)
  const { fields, setFields, resetFields } = useHostBotSettingsForm()
  const [modalMode, setModalMode] = useState<'create' | 'edit'>('create')
    const [editId, setEditId] = useState('')
  const {
    workspaceOptions,
    workspaceOptionsError,
    workspaceOptionsLoading,
    terminalsById,
    resetTerminals,
    loadWorkspaceOptions,
    modelOptions,
    modelOptionsError,
    modelOptionsLoading,
    refreshModelOptions,
    channelSlotOptions,
    channelSlotOptionsError,
    channelSlotOptionsLoading,
    refreshChannelSlotOptions,
    wakeSlotOptions,
    wakeSlotOptionsError,
    wakeSlotOptionsLoading,
    refreshWakeSlotOptions,
    llmSlotOptions,
    llmSlotOptionsError,
    llmSlotOptionsLoading,
    refreshLlmSlotOptions,
  } = useHostBotOptions(bots, setFields)
  const [saving, setSaving] = useState(false)
  const [migrating, setMigrating] = useState(false)
  const [busyId, setBusyId] = useState('')
  const creatingRef = useRef(false)
  const user = String(userId || '').trim()
  const activeSession = String(currentSessionId || '').trim()

  const closeSettings = useCallback(() => {
    if (saving || migrating) return
    setSettingsOpen(false)
    setEditId('')
    resetFields()
  }, [migrating, resetFields, saving])

  const revealSettingsTab = useCallback(
    (mode: 'create' | 'edit', title: string) => {
      setSettingsOpen(true)
      onOpenSettingsTab?.({ mode, title })
    },
    [onOpenSettingsTab],
  )

  const dismissSettingsTab = useCallback(() => {
    closeSettings()
    onCloseSettingsTab?.()
  }, [closeSettings, onCloseSettingsTab])

  const replaceBot = useCallback((bot: BotListItem) => {
    setBots((prev) => replaceBotInList(prev, bot))
  }, [])

  const refreshBot = useCallback(
    async (id: string): Promise<BotListItem | null> => {
      const botId = String(id || '').trim()
      if (!botId) return null
      try {
        const fresh = await fetchBot(botId)
        replaceBot(fresh)
        return fresh
      } catch {
        return null
      }
    },
    [replaceBot],
  )

  const refresh = useCallback(async (): Promise<BotListItem[]> => {
    if (!user) {
      setBots([])
      return []
    }
    const list = await fetchBotList()
    setBots(list)
    return list
  }, [user])

  useEffect(() => {
    if (!loggedIn || !user) {
      setBots([])
      resetTerminals()
      setLoading(false)
      return
    }
    let cancelled = false
    setLoading(true)
    void refresh()
      .catch((error) => {
        if (!cancelled) {
          toast.error(
            botOptionFailureText('bots', error),
          )
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    void loadWorkspaceOptions()
    return () => {
      cancelled = true
    }
  }, [loggedIn, user, refresh, toast, loadWorkspaceOptions, resetTerminals])

  useEffect(() => {
    onBotsChange?.(botsChangeSnapshot(bots, loading, migrating, editId))
  }, [bots, editId, loading, migrating, onBotsChange])

  // 插件 append 唤醒词：合并块表，闹钟入口与下次醒来面板即时刷新。
  useEffect(
    () =>
      subscribeBotWakeChanged((patch) => {
        setBots((prev) => applyBotWakeChanged(prev, patch))
      }),
    [],
  )

  // 长任务列表接口只给打开那一刻的回合快照；回合开始/结束时把 running 写回对应行。
  useEffect(
    () =>
      chatSessions.subscribeRunning((sid, running) => {
        setBots((prev) => applyBotSessionRunning(prev, sid, running))
      }),
    [],
  )

  const openSession = useCallback(
    (sid: string) => {
      if (!sid) return
      onActivateBot?.(sid)
      window.autoaiChatState?.({ sessionId: sid })
      postNative({ type: 'switchSession', sessionId: sid })
    },
    [onActivateBot],
  )

  const activate = useCallback(
    async (item: BotListItem) => {
      const id = botIdOf(item)
      if (!id) return
      void fetchBot(id).then(replaceBot).catch(() => undefined)
      const cached = botSessionIdOf(item)
      if (cached) openSession(cached)
      try {
        const fresh = await fetchBot(id)
        replaceBot(fresh)
        const sid = botSessionIdOf(fresh) || cached
        if (!sid) return
        openSession(sid)
      } catch {
        /* 列表里已有会话时仍可打开 */
      }
    },
    [openSession, replaceBot],
  )

  const openCreate = useCallback(() => {
    setModalMode('create')
    setEditId('')
    resetFields()
    revealSettingsTab('create', '新建助手')
    void refreshModelOptions(currentSessionId)
    void refreshChannelSlotOptions(currentSessionId)
    void refreshWakeSlotOptions(currentSessionId)
    void refreshLlmSlotOptions(currentSessionId)
    void loadWorkspaceOptions().then((rows) => {
      const only = singleWorkspaceDevice(rows)
      if (only !== null) {
        setFields((prev) => ({ ...prev, workspaceDevice: only }))
      }
    })
  }, [
    currentSessionId,
    loadWorkspaceOptions,
    refreshChannelSlotOptions,
    refreshLlmSlotOptions,
    refreshWakeSlotOptions,
    refreshModelOptions,
    resetFields,
    revealSettingsTab,
    setFields,
  ])

  const openEditItem = useCallback(async (item: BotListItem) => {
    const id = botIdOf(item)
    if (!id) return
    const tabTitle = botListTitle(item) || '助手设置'
    setModalMode('edit')
    setEditId(id)
    setFields(botFormForItem(item))
    revealSettingsTab('edit', tabTitle)
    void refreshModelOptions(botSessionIdOf(item) || currentSessionId)
    void refreshChannelSlotOptions(botSessionIdOf(item) || currentSessionId, id)
    void refreshWakeSlotOptions(botSessionIdOf(item) || currentSessionId, id)
    void refreshLlmSlotOptions(botSessionIdOf(item) || currentSessionId, id)
    void loadWorkspaceOptions(id)
    try {
      const fresh = await fetchBot(id)
      setFields(botFormForItem(fresh))
      replaceBot(fresh)
      revealSettingsTab('edit', botListTitle(fresh) || tabTitle)
      void refreshModelOptions(botSessionIdOf(fresh) || currentSessionId)
      void refreshChannelSlotOptions(botSessionIdOf(fresh) || currentSessionId, id)
      void refreshWakeSlotOptions(botSessionIdOf(fresh) || currentSessionId, id)
      void refreshLlmSlotOptions(botSessionIdOf(fresh) || currentSessionId, id)
    } catch {
      /* 先用列表里的名称和职责 */
    }
  }, [
    currentSessionId,
    loadWorkspaceOptions,
    refreshChannelSlotOptions,
    refreshLlmSlotOptions,
    refreshWakeSlotOptions,
    refreshModelOptions,
    replaceBot,
    revealSettingsTab,
    setFields,
  ])

  const openBot = useCallback((botId: string, focusPlugin?: string) => {
    const item = bots.find((row) => botIdOf(row) === String(botId || '').trim())
    if (!item) return
    setSettingsFocusPlugin(String(focusPlugin || '').trim())
    setSettingsFocusSeq((n) => n + 1)
    void openEditItem(item)
  }, [bots, openEditItem])

  const openDuty = useCallback(() => {
    const target = dutyTargetBot(bots)
    if (!target) {
      openCreate()
      return
    }
    void openEditItem(target)
  }, [bots, openCreate, openEditItem])

  const openSettings = useCallback((focusPlugin?: string) => {
    const focus = String(focusPlugin || '').trim()
    if (!bots.length) {
      setSettingsFocusPlugin(focus)
      setSettingsFocusSeq((n) => n + 1)
      openCreate()
      return
    }
    const id = botIdForSession(bots, activeSession)
    if (!id) return
    openBot(id, focus)
  }, [activeSession, bots, openBot, openCreate])

  const togglePause = useCallback(
    async (item: BotListItem) => {
      const id = botIdOf(item)
      if (!id || busyId) return
      setBusyId(id)
      try {
        const bot = await updateBot(id, { status: botPaused(item) ? 'running' : 'paused' })
        replaceBot(bot)
      } catch (error) {
        toast.error(botActionFailureText('toggle', error))
      } finally {
        setBusyId('')
      }
    },
    [busyId, replaceBot, toast],
  )

  const removeBot = useCallback(
    async (item: BotListItem) => {
      const id = botIdOf(item)
      const sid = botSessionIdOf(item)
      if (!id || busyId) return
      setBusyId(id)
      setBots((prev) => prev.filter((row) => botIdOf(row) !== id))
      try {
        await deleteBot(id)
        toast.success('已删除助手')
      } catch (error) {
        toast.error(botActionFailureText('delete', error))
        void refresh().catch(() => undefined)
        setBusyId('')
        return
      }
      if (sid) onSessionRemoved?.(sid)
      notifySessionListChanged()
      setBusyId('')
    },
    [busyId, onSessionRemoved, refresh, toast],
  )

  const workspaceLabelOf = useCallback(
    (device: string) => workspaceLabelFor(workspaceOptions, device),
    [workspaceOptions],
  )

  const submitModal = useCallback(async () => {
    if (saving || migrating || creatingRef.current) return
    const target = String(fields.workspaceDevice || '').trim()
    if (modalMode === 'create' && target) {
      const validation = botWorkspaceValidationError(workspaceOptions.length, target)
      if (validation) {
        toast.error(validation)
        return
      }
    }
    creatingRef.current = true
    setSaving(true)
    try {
      if (modalMode === 'create') {
        let bot = await createBot(botCreatePayload(fields, workspaceLabelOf(target)))
        if (fields.fastMode) {
          bot = await updateBot(botIdOf(bot), { fastMode: true })
        }
        replaceBot(bot)
        toast.success('已创建助手')
        setEditId(botIdOf(bot))
        setModalMode('edit')
        const boundDevice = target || botWorkspaceDeviceOf(bot)
        const boundLabel = target ? workspaceLabelOf(target) : botWorkspaceDeviceLabelOf(bot) || boundDevice
        setFields((prev) => ({
          ...prev,
          workspaceDevice: boundDevice,
          currentWorkspaceDevice: boundDevice,
          currentWorkspaceLabel: boundLabel,
        }))
        await activate(bot)
      } else {
        if (!editId) return
        const bot = await updateBot(editId, botUpdatePayload(fields))
        replaceBot({
          ...bot,
          workspaceDevice: fields.currentWorkspaceDevice || botWorkspaceDeviceOf(bot),
          workspaceDeviceLabel: fields.currentWorkspaceLabel || botWorkspaceDeviceLabelOf(bot),
        })
        toast.success('已保存')
        dismissSettingsTab()
      }
    } catch (error) {
      toast.error(botSubmitErrorText(modalMode, error))
    } finally {
      creatingRef.current = false
      setSaving(false)
    }
  }, [
    activate,
    dismissSettingsTab,
    editId,
    fields,
    migrating,
    modalMode,
    replaceBot,
    saving,
    setFields,
    toast,
    workspaceLabelOf,
    workspaceOptions.length,
  ])

  const migrateWorkspace = useCallback(async () => {
    const id = String(editId || '').trim()
    const target = String(fields.workspaceDevice || '').trim()
    if (!id || !target || migrating || saving) return
    if (target === fields.currentWorkspaceDevice) return
    setMigrating(true)
    const existing = bots.find((row) => botIdOf(row) === id)
    if (existing) replaceBot({ ...existing, migrating: true })
    try {
      const migrated = await migrateBotWorkspace(id, target, workspaceLabelOf(target))
      setFields((prev) => ({
        ...prev,
        currentWorkspaceDevice: migrated.workspaceDevice,
        currentWorkspaceLabel: migrated.workspaceDeviceLabel,
        workspaceDevice: migrated.workspaceDevice,
      }))
      if (existing) {
        replaceBot(migratedBotRow(existing, migrated))
      } else {
        const fresh = await fetchBot(id)
        replaceBot(migratedBotRow(fresh, migrated))
      }
      toast.success(migrateWorkspaceToastText(migrated.workspaceDeviceLabel, migrated.filesCopied))
    } catch (error) {
      if (existing) replaceBot({ ...existing, migrating: false })
      toast.error(botActionFailureText('migrate', error))
    } finally {
      setMigrating(false)
    }
  }, [
    bots,
    editId,
    fields,
    migrating,
    replaceBot,
    saving,
    setFields,
    toast,
    workspaceLabelOf,
  ])

  const body: ReactNode = (
    <HostBotListBody
      loggedIn={!!loggedIn}
      user={user}
      loading={loading}
      bots={bots}
      terminalsById={terminalsById}
      activeSession={activeSession}
      busyId={busyId}
      onActivate={(item) => {
        void activate(item)
      }}
      onTogglePause={(item) => {
        void togglePause(item)
      }}
      onSettings={(item) => {
        void openEditItem(item)
      }}
      onRemove={(item) => {
        void removeBot(item)
      }}
      onCreate={openCreate}
    />
  )

  const settingsModal: ReactNode = (
    <HostBotSettingsModal
      open={settingsOpen}
      mode={modalMode}
      botId={modalMode === 'edit' ? editId : ''}
      focusPlugin={settingsFocusPlugin}
      focusSeq={settingsFocusSeq}
      saving={saving}
      migrating={migrating}
      title={fields.title}
      duty={fields.duty}
      avatarUrl={fields.avatar}
      modelProviderId={fields.modelProviderId}
      subtaskModelProviderIds={fields.subtaskModelProviderIds}
      llmSlot={fields.llmSlot}
      subtaskLlmSlots={fields.subtaskLlmSlots}
      fastMode={fields.fastMode}
      channelSlots={fields.channelSlots}
      wakeSlots={fields.wakeSlots}
      workspaceDevice={fields.workspaceDevice}
      currentWorkspaceDevice={fields.currentWorkspaceDevice}
      currentWorkspaceLabel={fields.currentWorkspaceLabel}
      workspaceOptions={workspaceOptions}
      workspaceOptionsLoading={workspaceOptionsLoading}
      workspaceOptionsError={workspaceOptionsError}
      modelOptions={modelOptions}
      modelOptionsLoading={modelOptionsLoading}
      modelOptionsError={modelOptionsError}
      channelSlotOptions={channelSlotOptions}
      channelSlotOptionsLoading={channelSlotOptionsLoading}
      channelSlotOptionsError={channelSlotOptionsError}
      wakeSlotOptions={wakeSlotOptions}
      wakeSlotOptionsLoading={wakeSlotOptionsLoading}
      wakeSlotOptionsError={wakeSlotOptionsError}
      llmSlotOptions={llmSlotOptions}
      llmSlotOptionsLoading={llmSlotOptionsLoading}
      llmSlotOptionsError={llmSlotOptionsError}
      onClose={dismissSettingsTab}
      onSubmit={() => void submitModal()}
      onMigrateWorkspace={() => void migrateWorkspace()}
      onRefreshWorkspaces={() => loadWorkspaceOptions(editId)}
      onTitleChange={(value) => setFields((prev) => ({ ...prev, title: value }))}
      onDutyChange={(value) => setFields((prev) => ({ ...prev, duty: value }))}
      onAvatarChange={(value) => setFields((prev) => ({ ...prev, avatar: value }))}
      onAvatarClear={() => setFields((prev) => ({ ...prev, avatar: '' }))}
      onAvatarPickError={(message) => toast.error('头像处理失败: ' + message)}
      onModelProviderIdChange={(value) =>
        setFields((prev) => ({ ...prev, modelProviderId: value }))}
      onSubtaskModelProviderIdsChange={(value) =>
        setFields((prev) => ({ ...prev, subtaskModelProviderIds: value }))}
      onLlmSlotChange={(value) => setFields((prev) => ({ ...prev, llmSlot: value }))}
      onSubtaskLlmSlotsChange={(value) => setFields((prev) => ({ ...prev, subtaskLlmSlots: value }))}
      onFastModeChange={(value) => setFields((prev) => ({ ...prev, fastMode: value }))}
      onChannelSlotsChange={(value) => setFields((prev) => ({ ...prev, channelSlots: value }))}
      onWakeSlotsChange={(value) => setFields((prev) => ({ ...prev, wakeSlots: value }))}
      onWorkspaceDeviceChange={(value) =>
        setFields((prev) => ({ ...prev, workspaceDevice: value }))}
    />
  )

  return {
    body,
    settingsModal,
    openCreate,
    openDuty,
    openBot,
    openSettings,
    closeSettings,
    refreshBot,
  }
}
