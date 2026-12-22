import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { useToast } from '@/shared/ui'
import {
  getPluginContributionsSnapshot,
  pluginContributionsHydrated,
  refreshPluginContributions,
  setContributionsBot,
  setContributionsTerminal,
  subscribePluginContributions,
} from '@/features/plugins/contributionHost'
import { chatSessions } from '@/features/chat/session/chatSessions'
import { useChatSession } from '@/features/chat/session/hooks'
import { setCurrentSessionId } from '@/features/workbench/WorkbenchRuntime'
import { ModelSettingsDialog } from '@/features/llm-config/ModelSettingsDialog'
import { LOCAL_LOGIN_NOTICE_DISMISS_KEY, LocalLoginNotice } from './LocalLoginNotice'
import { isModelSettingsPath } from '@/features/llm-config/modelSettings'
import { NodesSettingsDialog } from '@/features/v2-nodes/NodesSettingsDialog'
import { MemorySettingsDialog } from '@/features/memory/MemorySettingsDialog'
import { isMemorySettingsPath } from '@/features/memory/memoryModel'
import { TaskHistoryDialog } from '@/features/tasks/TaskHistoryDialog'
import { isTasksPath, tasksPathForRun, tasksRunIdFromSearch } from '@/features/tasks/taskHistoryModel'
import { useTaskFailureWatcher } from '@/features/tasks/useTaskFailureWatcher'
import { isNodesSettingsPath } from '@/features/v2-nodes/nodeModel'
import { setOpenPluginViewHandler } from './openPluginView'
import { redirectToLogin } from '@/shared/loginRedirect'
import {
  getCurrentAuthUserOrNull,
  getLocalLoginEnabled,
  subscribeCurrentAuthUser,
} from '@/shared/authRuntime'
import { subscribeAllSessionEnv } from './sessionEnvBus'
import {
  closeHostChatSession,
  openHostChatSession,
  releaseIdleHostChatSessions,
} from './hostChatBind'
import {
  EMPTY_LAYOUT,
  HOST_COLUMN_RESIZER_WIDTH,
  MIN_CHAT_COLUMN_WIDTH,
  MIN_PLUGIN_PANEL_WIDTH,
  SIDEBAR_COLLAPSED_WIDTH,
  activateTab,
  catalogFromViews,
  clampLayoutColumns,
  closeTab,
  findTabType,
  loadLayout,
  openOrFocusTab,
  pruneUnavailableTypes,
  mainChatSessionId,
  bindMainChatSession,
  dropBotShelf,
  syncActiveShelf,
  unbindMainChatSession,
  saveLayout,
  setPluginPanelWidth,
  togglePluginPanel,
  viewTypeId,
  type HostTabLayout,
  type HostTabType,
} from './hostContentTabs'
import { isNativeHost, postNative } from './native'
import {
  fetchSessionOverrideEnv,
  mergeFetchedSessionEnv,
} from './sessionEnv'
import { sessionEnvLoadFailureText } from './sessionEnvFailureText'
import { permissionResponseFailureText } from './permissionResponseFailureText'
import { remoteOpenFailureText } from './remoteOpenFailureText'
import {
  readWorkSessionIdFromHash,
  syncWorkSessionHash,
} from './workSessionUrl'
import type { HostBotEditHandle, HostBotSettingsOpen } from './widgets/HostBotList'
import { BOT_SETTINGS_TAB_TYPE_ID } from './widgets/HostBotSettingsModal'
import {
  botIdForSession,
  botIdOf,
} from './botListApi'
import {
  SESSION_DETAIL_TAB_TYPE,
  SESSION_DETAIL_TAB_TYPE_ID,
  isSessionDetailTabType,
  sessionDetailTabType,
} from './widgets/HostSessionDetailTab'
import {
  SESSION_CHANGES_TAB_TYPE,
  isSessionChangesTabType,
  sessionChangesTabType,
} from './widgets/HostSessionChangesTab'
import {
  getVoiceCallSnapshot,
  startVoiceCallFor,
} from './bot-timeline/voiceCallController'
import {
  VOICE_CALL_TAB_TYPE,
  VOICE_CALL_TAB_TYPE_ID,
  isVoiceCallTabType,
  voiceCallTabType,
} from './widgets/HostVoiceCall'
import {
  COMPOSER_META_TAB_TYPES,
  CONTEXT_USAGE_TAB_TYPE,
  LONG_TASKS_TAB_TYPE,
  isComposerMetaTabType,
} from './widgets/HostMetaTabs'
import { useWorkspaceGate } from './useWorkspaceGate'
import {
  registerWorkspaceHostBridge,
  requestPluginSettingsFocus,
} from './workspaceHostBridge'
import { HostChatWorkspace } from './widgets/HostChatWorkspace'

import {
  sendPermissionResponse,
  type HostPermissionRequest,
} from './hostPermission'
import { HostPermissionDialog } from './HostPermissionDialog'
import { DesktopWindowControls } from '@/features/desktop-chrome/DesktopWindowControls'
import {
  HELP_TAB_TYPE,
  HELP_TAB_TYPE_ID,
} from '@/features/help/HostHelpPanel'
import { consumePluginSettingsFocus } from './workspaceHostBridge'
import {
  authIdentity,
  emptyBucket,
  hostEntryView,
  selectedWorkspaceId,
  type SessionBucket,
} from './autoAIHostAppModel'
import { HostHome } from './widgets/HostHome'
import { HostAuthGate } from './hostAuthGate'
import { useDismissibleFlag } from './useDismissibleFlag'
import { HostSidebarRail } from './widgets/HostSidebarRail'
import {
  installHostPermissionBridge,
  installHostSessionMetaBridge,
  installHostWindowBridge,
} from './hostWindowBindings'
import type { HostChatState } from './widgets/HostChat'
import { HostComposerArea } from './HostComposerArea'
import { HostPluginColumn } from './HostPluginColumn'
import { useHostPluginTabs } from './useHostPluginTabs'
import { useHostBotsState } from './useHostBotsState'

const BUILTIN_PLUGIN_TAB_TYPES = [
  HELP_TAB_TYPE,
  SESSION_DETAIL_TAB_TYPE,
  SESSION_CHANGES_TAB_TYPE,
  VOICE_CALL_TAB_TYPE,
  ...COMPOSER_META_TAB_TYPES,
]

/** autoai 固定三区宿主：左栏抽屉、中间聊天列（绑 mainSessionId）、右侧插件页签。 */
export function AutoAIHostApp() {
  const toast = useToast()
  const contrib = useSyncExternalStore(
    subscribePluginContributions,
    getPluginContributionsSnapshot,
  )
  const [chat, setChat] = useState<HostChatState>(() =>
    isNativeHost()
      ? { loggedIn: false }
      : { loggedIn: false, restoring: true, hasToken: true },
  )
  const [layout, setLayout] = useState<HostTabLayout>(EMPTY_LAYOUT)
  const {
    pluginMaximized,
    setPluginMaximized,
    setPluginCollapsedToIcon,
    thumbScaleVars,
    pluginTabs,
    showPluginIcon,
    mountedPluginTabs,
    shelfTabKeys,
    pluginPaneSnapRef,
  } = useHostPluginTabs(layout)
  const [buckets, setBuckets] = useState<Record<string, SessionBucket>>({})
  const [perm, setPerm] = useState<HostPermissionRequest | null>(null)
  /** 按会话挂起的权限请求；切走不 deny，切回再呈现。 */
  const pendingPermBySessionRef = useRef<Record<string, HostPermissionRequest>>({})
  const mainSidRef = useRef('')
  const botEditRef = useRef<HostBotEditHandle | null>(null)
  const [modelSettingsOpen, setModelSettingsOpen] = useState(() => isModelSettingsPath(window.location.pathname))
  const closeModelSettings = useCallback(() => {
    setModelSettingsOpen(false)
    if (isModelSettingsPath(window.location.pathname)) window.history.replaceState(null, '', '/')
  }, [])
  const [nodesSettingsOpen, setNodesSettingsOpen] = useState(() => isNodesSettingsPath(window.location.pathname))
  const closeNodesSettings = useCallback(() => {
    setNodesSettingsOpen(false)
    if (isNodesSettingsPath(window.location.pathname)) window.history.replaceState(null, '', '/')
  }, [])
  const openNodesSettings = useCallback(() => setNodesSettingsOpen(true), [])
  const [memorySettingsOpen, setMemorySettingsOpen] = useState(() => isMemorySettingsPath(window.location.pathname))
  const closeMemorySettings = useCallback(() => {
    setMemorySettingsOpen(false)
    if (isMemorySettingsPath(window.location.pathname)) window.history.replaceState(null, '', '/')
  }, [])
  const openMemorySettings = useCallback(() => setMemorySettingsOpen(true), [])
  const [taskHistoryOpen, setTaskHistoryOpen] = useState(() => isTasksPath(window.location.pathname))
  const [taskHighlightRun, setTaskHighlightRun] = useState(() =>
    isTasksPath(window.location.pathname) ? tasksRunIdFromSearch(window.location.search) : '',
  )
  const closeTaskHistory = useCallback(() => {
    setTaskHistoryOpen(false)
    if (isTasksPath(window.location.pathname)) window.history.replaceState(null, '', '/')
  }, [])
  const openTaskHistory = useCallback((runId?: string) => {
    setTaskHighlightRun(String(runId || '').trim())
    setTaskHistoryOpen(true)
    window.history.replaceState(null, '', tasksPathForRun(runId))
  }, [])
  useTaskFailureWatcher(Boolean(chat.loggedIn), openTaskHistory)
  const [onboardingDismissed, dismissOnboarding] = useDismissibleFlag('autobot.onboarding.dismissed')
  const [localLoginNoticeDismissed, dismissLocalLoginNotice] = useDismissibleFlag(
    LOCAL_LOGIN_NOTICE_DISMISS_KEY,
  )
  const inputRef = useRef<HTMLTextAreaElement | null>(null)
  const chatRef = useRef(chat)
  chatRef.current = chat
  const layoutRef = useRef(layout)
  layoutRef.current = layout
  /** 会话 env 已从 meta / HTTP 落到 Host；未就绪前不挂载依赖 env 的插件页。 */
  const [envReadyBySession, setEnvReadyBySession] = useState<Record<string, boolean>>({})
  const envFetchInflightRef = useRef(new Set<string>())
  const [authChecked, setAuthChecked] = useState(false)
  const shellRef = useRef<HTMLDivElement | null>(null)
  const viewRowRef = useRef<HTMLDivElement | null>(null)
  const authUser = useSyncExternalStore(
    subscribeCurrentAuthUser,
    getCurrentAuthUserOrNull,
  )
  const localLoginEnabled = useSyncExternalStore(
    subscribeCurrentAuthUser,
    getLocalLoginEnabled,
  )
  const loggedIn = !!authUser

  useEffect(() => {
    if (!loggedIn) return
    void refreshPluginContributions(true)
  }, [loggedIn])

  useEffect(() => {
    if (!authUser) return
    const ident = authIdentity(authUser)
    setChat((prev) => {
      if (
        prev.loggedIn &&
        prev.user === ident.id &&
        prev.userName === ident.name
      ) {
        return prev
      }
      return {
        ...prev,
        loggedIn: true,
        restoring: false,
        hasToken: true,
        authMessage: '',
        user: ident.id,
        userName: ident.name,
      }
    })
  }, [authUser])

  useEffect(() => {
    if (!authChecked || authUser) return
    if (isNativeHost()) return
    redirectToLogin()
  }, [authChecked, authUser])

  const views = useMemo(
    () => [...contrib.views].sort((a, b) => (a.order || 0) - (b.order || 0)),
    [contrib.views],
  )
  const catalog = useMemo(
    () => catalogFromViews(views.filter((row) => row.hostEntry !== 'settings')),
    [views],
  )
  const catalogRef = useRef(catalog)
  catalogRef.current = catalog
  // catalog 已是纯插件类型；页签栏图标查找另含宿主内置页签。
  const pluginTabTypes = useMemo(() => [...catalog, ...BUILTIN_PLUGIN_TAB_TYPES], [catalog])
  const viewsRef = useRef(views)
  viewsRef.current = views
  // 中间聊天列会话：只读 layout.mainSessionId
  const mainSid = useMemo(() => mainChatSessionId(layout), [layout])
  const currentSessionId = mainSid
  mainSidRef.current = mainSid
  const mainView = useChatSession(mainSid)
  // 插件装在各终端的工作空间里：贡献（页签、会话字段、设置）跟随主会话绑定的终端。
  const mainTerminal = String((mainSid && buckets[mainSid]?.env?.WS_WORKSPACE_DEVICE) || '').trim()
  const { ownedWorkspaceIds, hasUsableWorkspace } = useWorkspaceGate()

  const sessionDevice = selectedWorkspaceId(mainTerminal)
  const workspaceId = mainSid ? sessionDevice : ''
  const workspaceReady = !!mainSid && !!workspaceId && ownedWorkspaceIds.includes(workspaceId)
  useEffect(() => {
    if (!loggedIn) return
    const id = String(layout.activeBotId || '').trim()
    if (id) setContributionsBot(id)
    if (workspaceId) setContributionsTerminal(workspaceId)
  }, [loggedIn, workspaceId, layout.activeBotId])
  const persistLayout = useCallback((next: HostTabLayout) => {
    const snap = chatRef.current
    const user = String(snap.user || '').trim()
    if (user) saveLayout(user, next)
  }, [])

  const {
    botsLoading,
    assistantSessionIds,
    bots,
    migratingBotId,
    botsRef,
    wakeOpen,
    setWakeOpen,
    cancellingWake,
    deletingCronId,
    onBotsChange,
    onBotUpdated,
    onCancelWake,
    onDeleteWakeCron,
    onToggleWake,
  } = useHostBotsState(setLayout, persistLayout, toast)

  const commitLayout = useCallback(
    (next: HostTabLayout) => {
      const synced = syncActiveShelf(next)
      setLayout(synced)
      persistLayout(synced)
    },
    [persistLayout],
  )

  const bindMainWithBot = useCallback((layoutIn: HostTabLayout, sessionId: string) => {
    const sid = String(sessionId || '').trim()
    const botId = botIdForSession(botsRef.current, sid)
    return bindMainChatSession(layoutIn, sid, botId || undefined)
  }, [])

  useEffect(
    () =>
      installHostPermissionBridge({
        pending: pendingPermBySessionRef,
        mainSidRef,
        setPerm,
      }),
    [],
  )

  const patchBucket = useCallback((sid: string, patch: Partial<SessionBucket>) => {
    const id = String(sid || '').trim()
    if (!id) return
    setBuckets((prev) => {
      const cur = prev[id] || emptyBucket()
      return { ...prev, [id]: { ...cur, ...patch } }
    })
  }, [])

  useEffect(() => {
    document.getElementById('host-boot-login')?.remove()
    return installHostWindowBridge({
      setChat,
      setLayout,
      setAuthChecked,
      bindMainWithBot,
      persistLayout,
    })
  }, [bindMainWithBot, persistLayout])

  // layout 按 user 恢复，只在 user 变化时首次恢复。
  // 主会话：URL hash `#s/<id>` 优先，否则用上次落盘的 mainSessionId（刷新留在当前会话）。
  const userRestoredRef = useRef('')
  useEffect(() => {
    if (!loggedIn) return
    const user = String(chat.user || '').trim()
    if (!user) return
    if (user === userRestoredRef.current) return
    userRestoredRef.current = user
    const fromUrl = readWorkSessionIdFromHash()
    const saved = loadLayout(user)
    const mainSessionId = fromUrl || String(saved?.mainSessionId || '').trim()
    if (saved) {
      setLayout({ ...saved, mainSessionId })
    } else {
      const next = { ...EMPTY_LAYOUT, mainSessionId }
      setLayout(next)
      persistLayout(next)
    }
    syncWorkSessionHash(mainSessionId)
  }, [loggedIn, chat.user, persistLayout])

  // 主会话变化时同步 URL；hash 变更（前进/后退）时切回对应会话或草稿。
  useEffect(() => {
    syncWorkSessionHash(mainSid)
  }, [mainSid])

  useEffect(() => {
    const onHash = () => {
      const fromUrl = readWorkSessionIdFromHash()
      const cur = mainChatSessionId(layoutRef.current)
      if (fromUrl === cur) return
      if (!fromUrl) {
        commitLayout(unbindMainChatSession(layoutRef.current))
        setCurrentSessionId('')
        return
      }
      commitLayout(bindMainWithBot(layoutRef.current, fromUrl))
      setCurrentSessionId(fromUrl)
      postNative({ type: 'switchSession', sessionId: fromUrl })
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [bindMainWithBot, commitLayout])

  useEffect(() => {
    if (!pluginContributionsHydrated()) return
    const available = new Set(
      views.filter((row) => row.hostEntry !== 'settings').map((row) => row.plugin + ':' + row.id),
    )
    available.add(HELP_TAB_TYPE_ID)
    available.add(SESSION_DETAIL_TAB_TYPE_ID)
    available.add(SESSION_CHANGES_TAB_TYPE.id)
    available.add(VOICE_CALL_TAB_TYPE_ID)
    for (const row of COMPOSER_META_TAB_TYPES) available.add(row.id)
    setLayout((prev) => {
      const collect = (tabs: typeof prev.tabs) => {
        for (const tab of tabs) {
          if (
            isSessionDetailTabType(tab.typeId) ||
            isSessionChangesTabType(tab.typeId) ||
            isVoiceCallTabType(tab.typeId) ||
            isComposerMetaTabType(tab.typeId)
          ) {
            available.add(tab.typeId)
          }
        }
      }
      collect(prev.tabs)
      for (const shelf of Object.values(prev.tabsByBot || {})) {
        collect(shelf.tabs || [])
      }
      const next = syncActiveShelf(pruneUnavailableTypes(prev, available))
      if (next === prev) return prev
      persistLayout(next)
      return next
    })
  }, [views, persistLayout])

  // 主会话：有 sid 就 listen（工作区未就绪也订，否则状态/IM 收不到 WS）。
  useEffect(() => {
    if (mainSid) openHostChatSession(mainSid)
    setCurrentSessionId(mainSid)
    releaseIdleHostChatSessions(mainSid)
    setWakeOpen(false)
    // 切回主会话：呈现该会话挂起的权限；其它会话的弹窗先收起不 deny。
    const queued = mainSid ? pendingPermBySessionRef.current[mainSid] : undefined
    if (queued) {
      postNative({ type: 'permissionBlocking', blocking: true })
      setPerm(queued)
      return
    }
    setPerm((prev) => {
      if (!prev) return null
      const prevSid = String(prev.sessionId || '').trim()
      if (!prevSid || prevSid === mainSid) return prev
      return null
    })
  }, [mainSid])

  useEffect(
    () => chatSessions.subscribeRunning(() => releaseIdleHostChatSessions(mainSidRef.current)),
    [],
  )

  // 撤回的消息回到该会话输入框：放在已有草稿前面，并把焦点交给输入框。
  useEffect(
    () =>
      chatSessions.subscribeRecalled((sid, text) => {
        setBuckets((prev) => {
          const cur = prev[sid] || emptyBucket()
          const draft = cur.draft.trim() ? text + '\n' + cur.draft : text
          return { ...prev, [sid]: { ...cur, draft } }
        })
        if (sid === mainSidRef.current) inputRef.current?.focus()
      }),
    [],
  )

  useEffect(
    () =>
      installHostSessionMetaBridge({
        setBuckets,
        setEnvReadyBySession,
      }),
    [],
  )

  // 服务端写会话环境（插件动作、turn.started、其它窗口）后广播变更，bucket 跟随。
  useEffect(
    () =>
      subscribeAllSessionEnv((sid, patch) => {
        setBuckets((prev) => {
          const cur = prev[sid]
          if (!cur) return prev
          return { ...prev, [sid]: { ...cur, env: { ...cur.env, ...patch } } }
        })
      }),
    [],
  )

  // 有会话但 env 尚未就绪：HTTP 拉 overrides，避免只等 WS session.snapshot。
  useEffect(() => {
    const sid = String(mainSid || '').trim()
    if (!sid) return
    if (envReadyBySession[sid] || envFetchInflightRef.current.has(sid)) return
    envFetchInflightRef.current.add(sid)
    void fetchSessionOverrideEnv(sid)
      .then((env) => {
        setBuckets((prevBuckets) => {
          const cur = prevBuckets[sid] || emptyBucket()
          return {
            ...prevBuckets,
            [sid]: { ...cur, env: mergeFetchedSessionEnv(cur.env, env) },
          }
        })
        setEnvReadyBySession((prev) => (prev[sid] ? prev : { ...prev, [sid]: true }))
      })
      .catch((error) => {
        toast.error(sessionEnvLoadFailureText(error))
      })
      .finally(() => {
        envFetchInflightRef.current.delete(sid)
      })
  }, [mainSid, envReadyBySession, toast])

  /** 把一条用户消息投给指定会话（WS prompt 走 native 契约，web/桌面一致）。
   * 运行中为 Codex 式纠正（steer）：服务端注入当前回合；本地 echoPending 立刻出用户气泡。 */
  const dispatchHostPrompt = useCallback(
    (sessionId: string, text: string) => {
      const sid = String(sessionId || '').trim()
      const trimmed = text.trim()
      if (!sid || !trimmed) return
      patchBucket(sid, { draft: '' })
      const session = chatSessions.ensure(sid)
      if (!session.isRunning()) {
        session.beginTurn(trimmed)
      } else {
        session.echoPending(trimmed)
      }
      postNative({ type: 'task', text: trimmed, sessionId: sid })
    },
    [patchBucket],
  )

  const handleSend = useCallback(
    (text: string) => {
      const trimmed = text.trim()
      if (!trimmed) return
      const sid = mainChatSessionId(layoutRef.current)
      if (!sid) {
        toast.error('请先选择或创建助手')
        return
      }
      if (!workspaceReady) {
        toast.error('请先为助手配置可用的工作环境')
        return
      }
      dispatchHostPrompt(sid, trimmed)
    },
    [dispatchHostPrompt, toast, workspaceReady],
  )

  const handleActivate = useCallback(
    (key: string) => {
      const id = String(key || '').trim()
      commitLayout(activateTab(layoutRef.current, id))
    },
    [commitLayout],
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
    [commitLayout],
  )

  /** 助手设置已改为弹窗；顺带收掉布局里残留的旧页签。 */
  const pruneBotSettingsTab = useCallback(() => {
    const hit = layoutRef.current.tabs.find((row) => row.typeId === BOT_SETTINGS_TAB_TYPE_ID)
    if (!hit) return
    commitLayout(closeTab(layoutRef.current, hit.key))
  }, [commitLayout])

  const openBotSettingsTab = useCallback(
    (_info: HostBotSettingsOpen) => {
      pruneBotSettingsTab()
    },
    [pruneBotSettingsTab],
  )

  const closeBotSettingsTab = pruneBotSettingsTab

  /**
   * 助手删除 / 会话归档：丢掉本地转录 / bucket / 挂起权限 / listen。
   * 所属助手的页签架子一并清掉。若归档的是当前主会话：清空 mainSessionId。
   */
  const handleSessionArchived = useCallback(
    (sessionId: string) => {
      const sid = String(sessionId || '').trim()
      if (!sid) return
      const wasMain = mainChatSessionId(layoutRef.current) === sid
      let next = layoutRef.current
      const archivedBotId =
        botIdForSession(botsRef.current, sid) ||
        (wasMain ? String(next.activeBotId || '').trim() : '')
      if (wasMain) {
        next = { ...next, mainSessionId: '' }
      }
      if (archivedBotId) {
        next = dropBotShelf(next, archivedBotId)
      }
      commitLayout(next)
      closeHostChatSession(sid)
      // 关闭当前活跃会话窗口：清空 sessionId，避免左栏仍高亮已归档项。
      if (wasMain) {
        window.autoaiChatState?.({ sessionId: '' })
      }
      delete pendingPermBySessionRef.current[sid]
      setBuckets((prev) => {
        if (!Object.prototype.hasOwnProperty.call(prev, sid)) return prev
        const { [sid]: _removed, ...rest } = prev
        return rest
      })
      setPerm((prev) => {
        if (!prev) return null
        return String(prev.sessionId || '').trim() === sid ? null : prev
      })
    },
    [commitLayout],
  )

  const handleTogglePluginPanel = useCallback(() => {
    setPluginCollapsedToIcon(false)
    commitLayout(togglePluginPanel(layoutRef.current))
  }, [commitLayout])

  /** 缩略窗关闭：回到右上角小电脑图标，页签保留。 */
  const handleCollapsePluginToIcon = useCallback(() => {
    setPluginMaximized(false)
    setPluginCollapsedToIcon(true)
    if (layoutRef.current.pluginPanelOpen) {
      commitLayout(togglePluginPanel(layoutRef.current))
    }
  }, [commitLayout])

  const handlePluginPanelWidthChange = useCallback(
    (width: number) => {
      commitLayout(setPluginPanelWidth(layoutRef.current, width))
    },
    [commitLayout],
  )

  /** 插件列动态上限：宿主行宽减去会话列最小宽与分隔条。 */
  const getPluginMaxWidth = useCallback((rowWidth: number) => {
    return Math.max(
      MIN_PLUGIN_PANEL_WIDTH,
      Math.floor(rowWidth) - MIN_CHAT_COLUMN_WIDTH - HOST_COLUMN_RESIZER_WIDTH,
    )
  }, [])

  /**
   * 窗口缩放 / 视口变化时夹紧左右列，避免窄窗下聊天列被挤没。
   * 拖拽中（shell 带 is-column-resizing）跳过，以免覆盖指针实时宽度。
   */
  useEffect(() => {
    const shell = shellRef.current
    if (!shell) return

    const applyClamp = () => {
      if (shell.classList.contains('is-column-resizing')) return
      const shellWidth = shell.getBoundingClientRect().width
      const row = viewRowRef.current
      const rowWidth = row ? row.getBoundingClientRect().width : shellWidth
      const current = layoutRef.current
      const occupiedForSidebar =
        current.pluginPanelOpen && !pluginMaximized
          ? MIN_PLUGIN_PANEL_WIDTH + HOST_COLUMN_RESIZER_WIDTH
          : 0
      const next = clampLayoutColumns(
        current,
        shellWidth,
        rowWidth,
        occupiedForSidebar,
      )
      if (next !== current) commitLayout(next)
    }

    const ro = new ResizeObserver(() => applyClamp())
    ro.observe(shell)
    const row = viewRowRef.current
    if (row) ro.observe(row)
    window.visualViewport?.addEventListener('resize', applyClamp)
    window.addEventListener('resize', applyClamp)
    applyClamp()
    return () => {
      ro.disconnect()
      window.visualViewport?.removeEventListener('resize', applyClamp)
      window.removeEventListener('resize', applyClamp)
    }
  }, [
    commitLayout,
    pluginMaximized,
    layout.pluginPanelOpen,
    chat.user,
    botsLoading,
  ])

  const handleAdd = useCallback(
    (typeId: string) => {
      const type = findTabType(catalog, typeId)
      if (!type) return
      commitLayout(openOrFocusTab(layoutRef.current, type).layout)
    },
    [catalog, commitLayout],
  )

  /** 本窗口手势：打开或聚焦 plugin:view 页签（不经 plugin.call）。 */
  const bringPluginViewFront = useCallback(
    (plugin: string, view: string) => {
      const type = findTabType(catalogRef.current, viewTypeId(plugin, view))
      if (!type) return
      commitLayout(openOrFocusTab(layoutRef.current, type).layout)
    },
    [commitLayout],
  )

  useEffect(() => {
    setOpenPluginViewHandler(bringPluginViewFront)
    return () => setOpenPluginViewHandler(null)
  }, [bringPluginViewFront])

  /**
   * 打开当前会话所属助手的设置。focusPlugin 时滚到该插件配置。
   */
  const openPluginManager = useCallback((focusPlugin?: string) => {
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
  }, [commitLayout])

  /** 打开宿主内置帮助页签（文档 + 反馈）。 */
  const openHelp = useCallback(() => {
    commitLayout(openOrFocusTab(layoutRef.current, HELP_TAB_TYPE).layout)
  }, [commitLayout])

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
    [commitLayout],
  )

  /** 当前活跃插件页签是否为给定 typeId。 */
  const isBuiltinTabActive = useCallback(
    (typeId: string) =>
      layout.pluginPanelOpen &&
      pluginTabs.some(
        (tab) => tab.typeId === typeId && tab.key === layout.activePluginKey,
      ),
    [layout.activePluginKey, layout.pluginPanelOpen, pluginTabs],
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
    [commitLayout, openOrToggleBuiltinTab],
  )

  /** 打开或聚焦某会话的「变更」页签（文件变更列表）。 */
  const openSessionChanges = useCallback(
    (sessionId: string, title?: string) => {
      const sid = String(sessionId || '').trim()
      if (!sid) return
      const type = sessionChangesTabType(sid, title)
      commitLayout(openOrFocusTab(layoutRef.current, type, type.title).layout)
    },
    [commitLayout],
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
    [commitLayout, openOrToggleBuiltinTab],
  )

  useEffect(() => {
    window.autoaiOpenPluginManager = () => {
      void openPluginManager()
    }
    window.autoaiOpenCreateBot = () => {
      botEditRef.current?.openCreate()
    }
    return () => {
      window.autoaiOpenPluginManager = undefined
      window.autoaiOpenCreateBot = undefined
    }
  }, [openPluginManager])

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
    [commitLayout, toast, views],
  )

  useEffect(() => {
    return registerWorkspaceHostBridge({
      openRemote: openRemoteFromTerminal,
    })
  }, [openRemoteFromTerminal])

  const handleActivateBot = useCallback(
    (sessionId: string) => {
      commitLayout(bindMainWithBot(layoutRef.current, sessionId))
    },
    [bindMainWithBot, commitLayout],
  )

  const finishHostPermission = useCallback(
    (behavior: 'allow' | 'deny', updatedInput?: Record<string, unknown>) => {
      const current = perm
      if (!current) return
      setPerm(null)
      const sid = String(current.sessionId || '').trim()
      if (sid) delete pendingPermBySessionRef.current[sid]
      try {
        sendPermissionResponse(current, behavior, updatedInput)
      } catch (err) {
        toast.error(permissionResponseFailureText(behavior, err))
      }
    },
    [perm, toast],
  )

  // O5d / R20：到时限按拒绝处理——只关闭弹窗，不回传应答。
  const dismissTimedOutPermission = useCallback((requestId: string) => {
    setPerm((prev) => {
      if (!prev || prev.requestId !== requestId) return prev
      const sid = String(prev.sessionId || '').trim()
      if (sid) delete pendingPermBySessionRef.current[sid]
      return null
    })
  }, [])

  const hasUser = !!chat.user
  const showWorkspace = hasUser && !botsLoading
  const nativeHost = isNativeHost()

  if (!loggedIn) {
    return (
      <HostAuthGate
        loggedIn={false}
        authChecked={authChecked}
        nativeHost={nativeHost}
        chat={chat}
      />
    )
  }

  const ctxBase = {
    userId: chat.user,
  }
  const mainBucket = mainSid ? buckets[mainSid] || emptyBucket() : emptyBucket()
  const composerEnv = mainBucket.env
  const openBotDesktop = (botId: string) => {
    botEditRef.current?.openBot(botId, 'desktop')
  }
  const openModelSettings = () => setModelSettingsOpen(true)
  const pickWorkspacePage = (
    <HostHome
      title="先给助手选工作环境"
      bots={bots}
            onOpenSettings={openBotDesktop}
      onCreate={() => botEditRef.current?.openCreate()}
      onCreateFromTemplate={() => botEditRef.current?.openTemplates()}
      onOpenModelSettings={openModelSettings}
      onboardingDismissed={onboardingDismissed}
      onDismissOnboarding={dismissOnboarding}
    />
  )
  const pickBotPage = !hasUsableWorkspace ? (
    pickWorkspacePage
  ) : (
    <HostHome
      title="选一个助手"
      bots={bots}
            onOpen={handleActivateBot}
      onCreate={() => botEditRef.current?.openCreate()}
      onCreateFromTemplate={() => botEditRef.current?.openTemplates()}
      onOpenModelSettings={openModelSettings}
      onboardingDismissed={onboardingDismissed}
      onDismissOnboarding={dismissOnboarding}
    />
  )

  return (
    <div className="autoai-host-shell" ref={shellRef}>
      <div
        className="autoai-host-left-slot"
        style={{
          width: SIDEBAR_COLLAPSED_WIDTH,
          flex: `0 0 ${SIDEBAR_COLLAPSED_WIDTH}px`,
        }}
      >
      <HostSidebarRail
        nativeHost={nativeHost}
        collapsedWidth={SIDEBAR_COLLAPSED_WIDTH}
        chat={chat}
        ctx={{
          ...ctxBase,
          sessionId: currentSessionId,
          env: {
            ...(buckets[currentSessionId]?.env || {}),
          },
        }}
        onActivateBot={handleActivateBot}
        onBotsChange={onBotsChange}
        botEditRef={botEditRef}
        onSessionArchived={handleSessionArchived}
        onSessionRestored={handleActivateBot}
        onOpenBotSettingsTab={openBotSettingsTab}
        onCloseBotSettingsTab={closeBotSettingsTab}
        onOpenModelSettings={openModelSettings}
        onOpenNodesSettings={openNodesSettings}
        onOpenMemorySettings={openMemorySettings}
        onOpenTaskHistory={() => openTaskHistory()}
        onOpenHelp={openHelp}
      />
      </div>
      <main className="autoai-host-main">
        <LocalLoginNotice
          enabled={localLoginEnabled && !localLoginNoticeDismissed}
          onDismiss={dismissLocalLoginNotice}
        />
        {!showWorkspace ? (
          <>
            {nativeHost ? (
              <header className="host-chat-head" data-window-drag>
                <DesktopWindowControls />
              </header>
            ) : null}
            <div className="host-main-empty is-home">
              {botsLoading || hasUser ? null : <p>正在初始化会话…</p>}
            </div>
          </>
        ) : (
          <>
            <div className="host-view-row" ref={viewRowRef}>
              {/* 中间聊天列：单一 chat pane + composer，绑 mainSessionId */}
              <section
                className={
                  'host-chat-column'
                }
              >
                {nativeHost ? (
                  <header className="host-chat-head" data-window-drag>
                    {layout.pluginPanelOpen ? null : <DesktopWindowControls />}
                  </header>
                ) : null}
                <div className="host-chat-body">
                  {(() => {
                    const sid = mainSid
                    const bucket = mainBucket
                    const env = composerEnv
                    const composerCtx = { ...ctxBase, sessionId: sid, env }
                    return (
                      <div className="host-view-pane host-view-pane-chat is-active">
                        {!sid ? (
                          <div className="host-main-empty is-home">{pickBotPage}</div>
                        ) : (
                          <div className="host-chat-stack">
                            {!workspaceReady ? (
                              <div className="host-main-empty is-home">{pickWorkspacePage}</div>
                            ) : (
                              <HostChatWorkspace
                                sessionId={sid}
                                assistantSessionIds={assistantSessionIds}
                                bots={bots}
                                onBotUpdated={onBotUpdated}
                                contentCtx={composerCtx}
                              />
                            )}
                          </div>
                        )}
                        {sid && workspaceReady ? (
                          <HostComposerArea
                            sessionId={sid}
                            bots={bots}
                            assistantSessionIds={assistantSessionIds}
                            migratingBotId={migratingBotId}
                            draft={bucket.draft}
                            inputRef={inputRef}
                            contextUsage={mainView.contextUsage}
                            turn={mainView.turn}
                            stage={mainView.stage}
                            notice={mainView.notice}
                            wakeOpen={wakeOpen}
                            cancellingWake={cancellingWake}
                            deletingCronId={deletingCronId}
                            isBuiltinTabActive={isBuiltinTabActive}
                            onOpenModelSettings={openModelSettings}
                            onDraftChange={(text) => patchBucket(sid, { draft: text })}
                            onSend={handleSend}
                            onCloseWake={() => setWakeOpen(false)}
                            onToggleWake={(bot) => onToggleWake(bot)}
                            onCancelWake={onCancelWake}
                            onDeleteWakeCron={onDeleteWakeCron}
                            onOpenContextUsage={() => {
                              setWakeOpen(false)
                              openOrToggleBuiltinTab(
                                CONTEXT_USAGE_TAB_TYPE,
                                CONTEXT_USAGE_TAB_TYPE.title,
                              )
                            }}
                            onOpenVoiceCall={() => {
                              setWakeOpen(false)
                              openVoiceCall(sid, { toggle: true })
                            }}
                            onOpenLongTasks={(bot) => {
                              setWakeOpen(false)
                              const id = botIdOf(bot)
                              if (id) {
                                void botEditRef.current?.refreshBot(id)
                              }
                              openOrToggleBuiltinTab(LONG_TASKS_TAB_TYPE, LONG_TASKS_TAB_TYPE.title)
                            }}
                            onOpenSessionDetail={() => {
                              setWakeOpen(false)
                              openSessionDetail(sid, '执行', { toggle: true })
                            }}
                            onSessionArchived={handleSessionArchived}
                          />
                        ) : null}
                      </div>
                    )
                  })()}
                </div>
              </section>

              <HostPluginColumn
                layout={layout}
                pluginTabs={pluginTabs}
                pluginTabTypes={pluginTabTypes}
                catalog={catalog}
                mountedPluginTabs={mountedPluginTabs}
                shelfTabKeys={shelfTabKeys}
                pluginMaximized={pluginMaximized}
                showPluginIcon={showPluginIcon}
                thumbScaleVars={thumbScaleVars}
                chatSid={mainSid}
                buckets={buckets}
                userId={ctxBase.userId}
                bots={bots}
                migratingBotId={migratingBotId}
                views={views}
                paneSnapRef={pluginPaneSnapRef}
                contextUsage={mainView.contextUsage}
                pickWorkspacePage={pickWorkspacePage}
                onActivate={handleActivate}
                onClose={handleClose}
                onAdd={handleAdd}
                onToggleMaximize={() => setPluginMaximized((v) => !v)}
                onTogglePluginPanel={handleTogglePluginPanel}
                onCollapsePluginToIcon={handleCollapsePluginToIcon}
                onWidthChange={handlePluginPanelWidthChange}
                getPluginMaxWidth={getPluginMaxWidth}
                onOpenSessionDetail={openSessionDetail}
                onOpenSessionChanges={openSessionChanges}
                onEnvPatched={(sessionId, env) =>
                  setBuckets((prev) => {
                    const cur = prev[sessionId] || emptyBucket()
                    return {
                      ...prev,
                      [sessionId]: { ...cur, env: { ...cur.env, ...env } },
                    }
                  })
                }
              />
            </div>
          </>
        )}
      </main>
      {perm ? (
        <HostPermissionDialog
          perm={perm}
          onDeny={() => finishHostPermission('deny')}
          onAllow={(updatedInput) => finishHostPermission('allow', updatedInput)}
          onTimeout={() => dismissTimedOutPermission(perm.requestId)}
        />
      ) : null}
      <ModelSettingsDialog open={modelSettingsOpen} onClose={closeModelSettings} />
      <NodesSettingsDialog open={nodesSettingsOpen} onClose={closeNodesSettings} />
      <MemorySettingsDialog open={memorySettingsOpen} onClose={closeMemorySettings} />
      <TaskHistoryDialog
        open={taskHistoryOpen}
        onClose={closeTaskHistory}
        highlightRunId={taskHighlightRun}
      />
    </div>
  )
}
