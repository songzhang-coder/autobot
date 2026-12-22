import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import {
  botDutyOf,
  botIdForSession,
  botIdOf,
  botListTitle,
  botPaused,
  botSessionIdOf,
  botTasksOf,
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
import { fetchHostTerminals } from '../hostTerminalsApi'
import { useToast } from '@/shared/ui'
import type { HostTerminalRow } from '../hostTerminalsApi'
import { HostBotListBody } from './HostBotListBody'
import { botActionFailureText } from './botActionFailureText'
import { botOptionFailureText } from './botOptionFailureText'
import {
  botCreatePayload,
  botFormForItem,
  botSubmitErrorText,
  botUpdatePayload,
  botWorkspaceValidationError,
  type HostBotFormValues,
} from './hostBotSettingsForm'
import {
  loadChannelSlotOptions,
  loadModelProviderOptions,
  loadWakeSlotOptions,
} from './hostBotListOptions'
import {
  HostBotSettingsModal,
  type HostBotChannelSlotOption,
  type HostBotModelOption,
  type HostBotWorkspaceOption,
} from './HostBotSettingsModal'
import { TemplatePickerModal } from '@/features/templates/TemplatePickerModal'
import type { BotTemplate } from '@/features/templates/botTemplatesApi'
import { templateDutyText } from '@/features/templates/templateModel'

export const HOST_BOT_DRAWER_ID = 'builtin:bots'

export type HostBotEditHandle = {
  openCreate: () => void
  /** 打开「从模板开始」弹窗；选中模板后预填新建表单。 */
  openTemplates: () => void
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

export type HostBotsChange = {
  count: number
  loading: boolean
  sessionIds: string[]
  bots: BotListItem[]
  /** 正在迁移工作环境的助手 id；输入与唤醒需锁定。 */
  migratingBotId: string
}

export type HostBotSettingsOpen = {
  mode: 'create' | 'edit'
  title: string
}

type UseHostBotListOptions = {
  userId?: string
  loggedIn?: boolean
  currentSessionId?: string
  onActivateBot?: (sessionId: string) => void
  onBotsChange?: (state: HostBotsChange) => void
  onSessionArchived?: (sessionId: string) => void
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
  onSessionArchived,
  onOpenSettingsTab,
  onCloseSettingsTab,
}: UseHostBotListOptions) {
  const toast = useToast()
  const [bots, setBots] = useState<BotListItem[]>([])
  const [loading, setLoading] = useState(true)
    const [settingsOpen, setSettingsOpen] = useState(false)
  const [templatePickerOpen, setTemplatePickerOpen] = useState(false)
  const [settingsFocusPlugin, setSettingsFocusPlugin] = useState('')
  const [settingsFocusSeq, setSettingsFocusSeq] = useState(0)
  const [modalMode, setModalMode] = useState<'create' | 'edit'>('create')
  const [editId, setEditId] = useState('')
  const [editTitle, setEditTitle] = useState('')
  const [editDuty, setEditDuty] = useState('')
  const [editAvatar, setEditAvatar] = useState('')
  const [editModelProviderId, setEditModelProviderId] = useState('')
  const [editSubtaskModelProviderIds, setEditSubtaskModelProviderIds] = useState<string[]>([])
  const [editFastMode, setEditFastMode] = useState(false)
  const [editChannelSlots, setEditChannelSlots] = useState<string[]>([])
  const [editWakeSlots, setEditWakeSlots] = useState<string[]>([])
  const [editWorkspaceDevice, setEditWorkspaceDevice] = useState('')
  const [currentWorkspaceDevice, setCurrentWorkspaceDevice] = useState('')
  const [currentWorkspaceLabel, setCurrentWorkspaceLabel] = useState('')
  const [workspaceOptions, setWorkspaceOptions] = useState<HostBotWorkspaceOption[]>([])
  const [workspaceOptionsError, setWorkspaceOptionsError] = useState('')
  const [workspaceOptionsLoading, setWorkspaceOptionsLoading] = useState(false)
  const [terminalsById, setTerminalsById] = useState<Record<string, HostTerminalRow>>({})
  const [modelOptions, setModelOptions] = useState<HostBotModelOption[]>([])
  const [modelOptionsError, setModelOptionsError] = useState('')
  const [modelOptionsLoading, setModelOptionsLoading] = useState(false)
  const [channelSlotOptions, setChannelSlotOptions] = useState<HostBotChannelSlotOption[]>([])
  const [channelSlotOptionsError, setChannelSlotOptionsError] = useState('')
  const [channelSlotOptionsLoading, setChannelSlotOptionsLoading] = useState(false)
  const [wakeSlotOptions, setWakeSlotOptions] = useState<HostBotChannelSlotOption[]>([])
  const [wakeSlotOptionsError, setWakeSlotOptionsError] = useState('')
  const [wakeSlotOptionsLoading, setWakeSlotOptionsLoading] = useState(false)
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
    setEditTitle('')
    setEditDuty('')
    setEditAvatar('')
    setEditModelProviderId('')
    setEditSubtaskModelProviderIds([])
    setEditFastMode(false)
    setEditChannelSlots([])
    setEditWakeSlots([])
    setEditWorkspaceDevice('')
    setCurrentWorkspaceDevice('')
    setCurrentWorkspaceLabel('')
  }, [migrating, saving])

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
    const id = botIdOf(bot)
    setBots((prev) => {
      if (prev.some((row) => botIdOf(row) === id)) {
        return prev.map((row) => (botIdOf(row) === id ? bot : row))
      }
      return [bot, ...prev]
    })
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

  const loadWorkspaceOptions = useCallback(async (): Promise<HostBotWorkspaceOption[]> => {
    setWorkspaceOptionsLoading(true)
    setWorkspaceOptionsError('')
    try {
      const { terminals } = await fetchHostTerminals()
      const byId: Record<string, HostTerminalRow> = {}
      for (const row of terminals) {
        if (row.id) byId[row.id] = row
      }
      setTerminalsById(byId)
      const options: HostBotWorkspaceOption[] = terminals
        .filter((row) => row.workspaceOk || row.provisionedBy === 'platform')
        .map((row) => ({
          value: row.id,
          label: row.displayName || row.label || row.id,
        }))
      setWorkspaceOptions(options)
      return options
    } catch (error) {
      setTerminalsById({})
      setWorkspaceOptions([])
      setWorkspaceOptionsError(botOptionFailureText('workspace', error))
      return []
    } finally {
      setWorkspaceOptionsLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!loggedIn || !user) {
      setBots([])
      setTerminalsById({})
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
  }, [loggedIn, user, refresh, toast, loadWorkspaceOptions])

  useEffect(() => {
    // 只报助手本尊会话：长任务走普通聊天列，不能进 assistantSessionIds。
    const listedMigrating = bots.find((row) => row.migrating)
    onBotsChange?.({
      count: bots.length,
      loading,
      sessionIds: bots.map((row) => botSessionIdOf(row)).filter(Boolean),
      bots,
      migratingBotId: listedMigrating
        ? botIdOf(listedMigrating)
        : migrating
          ? String(editId || '').trim()
          : '',
    })
  }, [bots, editId, loading, migrating, onBotsChange])

  // 插件 append 唤醒词：合并块表，闹钟入口与下次醒来面板即时刷新。
  useEffect(
    () =>
      subscribeBotWakeChanged((patch) => {
        setBots((prev) => {
          const i = prev.findIndex((row) => botIdOf(row) === patch.id)
          if (i < 0) return prev
          const cur = prev[i]
          if (!cur) return prev
          const next = prev.slice()
          next[i] = {
            ...cur,
            nextWakeAt: patch.nextWakeAt,
            wakeText: patch.wakeText,
            wakeBlocks: patch.wakeBlocks,
            wakeCron: patch.wakeCron,
          }
          return next
        })
      }),
    [],
  )

  // 长任务列表接口只给打开那一刻的回合快照；回合开始/结束时把 running 写回对应行。
  useEffect(
    () =>
      chatSessions.subscribeRunning((sid, running) => {
        setBots((prev) => {
          let touched = false
          const next = prev.map((bot) => {
            const tasks = botTasksOf(bot)
            const hit = tasks.find((task) => task.sessionId === sid)
            if (!hit || !!hit.running === running) return bot
            touched = true
            return {
              ...bot,
              tasks: tasks.map((task) =>
                task.sessionId === sid ? { ...task, running } : task,
              ),
            }
          })
          return touched ? next : prev
        })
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

  const refreshModelOptions = useCallback(async (sessionId?: string) => {
    setModelOptionsLoading(true)
    try {
      const rows = await loadModelProviderOptions(sessionId)
      setModelOptions(rows)
      setModelOptionsError('')
      const valid = new Set(rows.map((row) => row.value))
      // LLM Switch 重建服务商后旧 id 会失效；勾选态里看不见，保存时却会带上，这里按现网目录收口。
      setEditSubtaskModelProviderIds((prev) => prev.filter((id) => valid.has(id)))
      setEditModelProviderId((prev) => (prev && !valid.has(prev) ? '' : prev))
    } catch (error) {
      setModelOptions([])
      setModelOptionsError(botOptionFailureText('model', error))
    } finally {
      setModelOptionsLoading(false)
    }
  }, [])


  const refreshChannelSlotOptions = useCallback(
    async (sessionId?: string, currentBotId = '') => {
      setChannelSlotOptionsLoading(true)
      try {
        const rows = await loadChannelSlotOptions(bots, currentBotId, sessionId)
        setChannelSlotOptions(rows)
        setChannelSlotOptionsError('')
        const valid = new Set(rows.map((row) => row.value))
        setEditChannelSlots((prev) => prev.filter((id) => valid.has(id)))
      } catch (error) {
        setChannelSlotOptions([])
        setChannelSlotOptionsError(botOptionFailureText('channel', error))
      } finally {
        setChannelSlotOptionsLoading(false)
      }
    },
    [bots],
  )

  const refreshWakeSlotOptions = useCallback(
    async (sessionId?: string, currentBotId = '') => {
      setWakeSlotOptionsLoading(true)
      try {
        const rows = await loadWakeSlotOptions(bots, currentBotId, sessionId)
        setWakeSlotOptions(rows)
        setWakeSlotOptionsError('')
        const valid = new Set(rows.map((row) => row.value))
        setEditWakeSlots((prev) => prev.filter((id) => valid.has(id)))
      } catch (error) {
        setWakeSlotOptions([])
        setWakeSlotOptionsError(botOptionFailureText('wake', error))
      } finally {
        setWakeSlotOptionsLoading(false)
      }
    },
    [bots],
  )

  const formValues = (): HostBotFormValues => ({
    title: editTitle,
    duty: editDuty,
    avatar: editAvatar,
    modelProviderId: editModelProviderId,
    subtaskModelProviderIds: editSubtaskModelProviderIds,
    fastMode: editFastMode,
    channelSlots: editChannelSlots,
    wakeSlots: editWakeSlots,
    workspaceDevice: editWorkspaceDevice,
    currentWorkspaceDevice,
    currentWorkspaceLabel,
  })

  const applyForm = (form: HostBotFormValues) => {
    setEditTitle(form.title)
    setEditDuty(form.duty)
    setEditAvatar(form.avatar)
    setEditModelProviderId(form.modelProviderId)
    setEditSubtaskModelProviderIds(form.subtaskModelProviderIds)
    setEditFastMode(form.fastMode)
    setEditChannelSlots(form.channelSlots)
    setEditWakeSlots(form.wakeSlots)
    setEditWorkspaceDevice(form.workspaceDevice)
    setCurrentWorkspaceDevice(form.currentWorkspaceDevice)
    setCurrentWorkspaceLabel(form.currentWorkspaceLabel)
  }

    const startCreate = useCallback((prefillTitle: string, prefillDuty: string) => {
    setModalMode('create')
    setEditId('')
    setEditTitle(prefillTitle)
    setEditDuty(prefillDuty)
    setEditAvatar('')
    setEditModelProviderId('')
    setEditSubtaskModelProviderIds([])
    setEditChannelSlots([])
    setEditWakeSlots([])
    setEditWorkspaceDevice('')
    setCurrentWorkspaceDevice('')
    setCurrentWorkspaceLabel('')
    revealSettingsTab('create', '新建助手')
    void refreshModelOptions(currentSessionId)
    void refreshChannelSlotOptions(currentSessionId)
    void refreshWakeSlotOptions(currentSessionId)
    void loadWorkspaceOptions().then((rows) => {
      if (rows.length === 1) setEditWorkspaceDevice(rows[0].value)
    })
  }, [
    currentSessionId,
    loadWorkspaceOptions,
    refreshChannelSlotOptions,
    refreshWakeSlotOptions,
    refreshModelOptions,
    revealSettingsTab,
  ])

  const openCreate = useCallback(() => {
    startCreate('', '')
  }, [startCreate])

  const openTemplates = useCallback(() => {
    setTemplatePickerOpen(true)
  }, [])

  const applyTemplate = useCallback((tpl: BotTemplate) => {
    setTemplatePickerOpen(false)
    startCreate(tpl.name, templateDutyText(tpl))
  }, [startCreate])

  const openEditItem = useCallback(async (item: BotListItem) => {
    const id = botIdOf(item)
    if (!id) return
    const tabTitle = botListTitle(item) || '助手设置'
    setModalMode('edit')
    setEditId(id)
    applyForm(botFormForItem(item))
    revealSettingsTab('edit', tabTitle)
    void refreshModelOptions(botSessionIdOf(item) || currentSessionId)
    void refreshChannelSlotOptions(botSessionIdOf(item) || currentSessionId, id)
    void refreshWakeSlotOptions(botSessionIdOf(item) || currentSessionId, id)
    void loadWorkspaceOptions()
    try {
      const fresh = await fetchBot(id)
      applyForm(botFormForItem(fresh))
      replaceBot(fresh)
      revealSettingsTab('edit', botListTitle(fresh) || tabTitle)
      void refreshModelOptions(botSessionIdOf(fresh) || currentSessionId)
      void refreshChannelSlotOptions(botSessionIdOf(fresh) || currentSessionId, id)
      void refreshWakeSlotOptions(botSessionIdOf(fresh) || currentSessionId, id)
    } catch {
      /* 先用列表里的名称和职责 */
    }
  }, [
    currentSessionId,
    loadWorkspaceOptions,
    refreshChannelSlotOptions,
    refreshWakeSlotOptions,
    refreshModelOptions,
    replaceBot,
    revealSettingsTab,
  ])

  const openBot = useCallback((botId: string, focusPlugin?: string) => {
    const item = bots.find((row) => botIdOf(row) === String(botId || '').trim())
    if (!item) return
    setSettingsFocusPlugin(String(focusPlugin || '').trim())
    setSettingsFocusSeq((n) => n + 1)
    void openEditItem(item)
  }, [bots, openEditItem])

  const openDuty = useCallback(() => {
    const emptyDuty = bots.find((row) => !botDutyOf(row).trim())
    if (!bots.length) {
      openCreate()
      return
    }
    void openEditItem(emptyDuty || bots[0])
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
      if (sid) onSessionArchived?.(sid)
      notifySessionListChanged()
      setBusyId('')
    },
    [busyId, onSessionArchived, refresh, toast],
  )

  const workspaceLabelOf = useCallback(
    (device: string) => {
      const id = String(device || '').trim()
      if (!id) return ''
      return workspaceOptions.find((row) => row.value === id)?.label || id
    },
    [workspaceOptions],
  )

  const submitModal = useCallback(async () => {
    if (saving || migrating || creatingRef.current) return
    const target = String(editWorkspaceDevice || '').trim()
    if (modalMode === 'create') {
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
        let bot = await createBot(botCreatePayload(formValues(), workspaceLabelOf(target)))
        if (editFastMode) {
          bot = await updateBot(botIdOf(bot), { fastMode: true })
        }
        replaceBot(bot)
        toast.success('已创建助手')
        setEditId(botIdOf(bot))
        setModalMode('edit')
        setCurrentWorkspaceDevice(target)
        setCurrentWorkspaceLabel(workspaceLabelOf(target))
        await activate(bot)
      } else {
        if (!editId) return
        const bot = await updateBot(editId, botUpdatePayload(formValues()))
        replaceBot({
          ...bot,
          workspaceDevice: currentWorkspaceDevice || botWorkspaceDeviceOf(bot),
          workspaceDeviceLabel: currentWorkspaceLabel || botWorkspaceDeviceLabelOf(bot),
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
    currentWorkspaceDevice,
    currentWorkspaceLabel,
    dismissSettingsTab,
    editAvatar,
    editChannelSlots,
    editWakeSlots,
    editDuty,
    editId,
    editModelProviderId,
    editSubtaskModelProviderIds,
    editFastMode,
    editTitle,
    editWorkspaceDevice,
    migrating,
    modalMode,
    replaceBot,
    saving,
    toast,
    workspaceLabelOf,
    workspaceOptions.length,
  ])

  const migrateWorkspace = useCallback(async () => {
    const id = String(editId || '').trim()
    const target = String(editWorkspaceDevice || '').trim()
    if (!id || !target || migrating || saving) return
    if (target === currentWorkspaceDevice) return
    setMigrating(true)
    const existing = bots.find((row) => botIdOf(row) === id)
    if (existing) replaceBot({ ...existing, migrating: true })
    try {
      const migrated = await migrateBotWorkspace(id, target, workspaceLabelOf(target))
      setCurrentWorkspaceDevice(migrated.workspaceDevice)
      setCurrentWorkspaceLabel(migrated.workspaceDeviceLabel)
      setEditWorkspaceDevice(migrated.workspaceDevice)
      if (existing) {
        replaceBot({
          ...existing,
          migrating: false,
          workspaceDevice: migrated.workspaceDevice,
          workspaceDeviceLabel: migrated.workspaceDeviceLabel,
        })
      } else {
        const fresh = await fetchBot(id)
        replaceBot({
          ...fresh,
          migrating: false,
          workspaceDevice: migrated.workspaceDevice,
          workspaceDeviceLabel: migrated.workspaceDeviceLabel,
        })
      }
      toast.success(
        migrated.filesCopied > 0
          ? `已迁移到 ${migrated.workspaceDeviceLabel}（${migrated.filesCopied} 个文件）`
          : `已切换到 ${migrated.workspaceDeviceLabel}`,
      )
    } catch (error) {
      if (existing) replaceBot({ ...existing, migrating: false })
      toast.error(botActionFailureText('migrate', error))
    } finally {
      setMigrating(false)
    }
  }, [
    bots,
    currentWorkspaceDevice,
    editId,
    editWorkspaceDevice,
    migrating,
    replaceBot,
    saving,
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
      onCreateFromTemplate={openTemplates}
    />
  )

  const settingsModal: ReactNode = (
    <>
      <TemplatePickerModal
        open={templatePickerOpen}
        onClose={() => setTemplatePickerOpen(false)}
        onPick={applyTemplate}
      />
      <HostBotSettingsModal
      open={settingsOpen}
      mode={modalMode}
      botId={modalMode === 'edit' ? editId : ''}
      focusPlugin={settingsFocusPlugin}
      focusSeq={settingsFocusSeq}
      saving={saving}
      migrating={migrating}
      title={editTitle}
      duty={editDuty}
      avatarUrl={editAvatar}
      modelProviderId={editModelProviderId}
      subtaskModelProviderIds={editSubtaskModelProviderIds}
      fastMode={editFastMode}
      channelSlots={editChannelSlots}
      wakeSlots={editWakeSlots}
      workspaceDevice={editWorkspaceDevice}
      currentWorkspaceDevice={currentWorkspaceDevice}
      currentWorkspaceLabel={currentWorkspaceLabel}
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
      onClose={dismissSettingsTab}
      onSubmit={() => void submitModal()}
      onMigrateWorkspace={() => void migrateWorkspace()}
      onRefreshWorkspaces={loadWorkspaceOptions}
      onTitleChange={setEditTitle}
      onDutyChange={setEditDuty}
      onAvatarChange={setEditAvatar}
      onAvatarClear={() => setEditAvatar('')}
      onAvatarPickError={(message) => toast.error('头像处理失败: ' + message)}
      onModelProviderIdChange={setEditModelProviderId}
      onSubtaskModelProviderIdsChange={setEditSubtaskModelProviderIds}
      onFastModeChange={setEditFastMode}
      onChannelSlotsChange={setEditChannelSlots}
      onWakeSlotsChange={setEditWakeSlots}
            onWorkspaceDeviceChange={setEditWorkspaceDevice}
      />
    </>
  )

  return {
    body,
    settingsModal,
    openCreate,
    openTemplates,
    openDuty,
    openBot,
    openSettings,
    closeSettings,
    refreshBot,
  }
}
