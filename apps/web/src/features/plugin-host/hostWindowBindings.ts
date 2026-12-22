/**
 * 宿主窗口全局桥：把 `window.autoai*` 回调（登录/登出/聊天状态/权限/会话 env）
 * 从 AutoAIHostApp 的巨型组件里拆出来，集中安装并在卸载时清理。
 *
 * 行为与拆分前逐条一致：只改状态写入位置，不改协议字段。
 */
import type { AuthUser } from '@/shared/types'
import { hydrateAuthUser } from '@/shared/auth'
import { redirectToLogin } from '@/shared/loginRedirect'
import {
  clearCurrentAuthUser,
  getCurrentAuthUserOrNull,
  setCurrentAuthUser,
} from '@/shared/authRuntime'
import {
  applyPluginContributionsBody,
  refreshPluginContributions,
} from '@/features/plugins/contributionHost'
import { chatSessions } from '@/features/chat/session/chatSessions'
import { applyHostEnvelope } from './hostEnvelope'
import { isNativeHost, postNative } from './native'
import { syncActiveShelf, type HostTabLayout } from './hostContentTabs'
import type { HostChatState } from './widgets/HostChat'
import type { HostPermissionRequest } from './hostPermission'
import { emptyBucket, type SessionBucket } from './autoAIHostAppModel'
import { mergeFetchedSessionEnv } from './sessionEnv'

declare global {
  interface Window {
    autoaiNeedLogin?: (opened: boolean) => void
    autoaiReady?: (user: string) => void
    autoaiLoggedOut?: () => void
    autoaiOffline?: (message: string) => void
    autoaiChatState?: (next: HostChatState) => void
    /** 带 sessionId：该会话回合失败收口；不带：登录 / 连线提示。 */
    autoaiChatError?: (msg: string, sessionId?: string) => void
    autoaiChatEnvelope?: (data: unknown) => void
    /** 会话连接断开：各会话等下一次附着快照。 */
    autoaiChatDetached?: () => void
    autoaiRefreshHost?: () => void
    /** 原生托盘「设置」：打开当前会话所属助手的设置。 */
    autoaiOpenPluginManager?: () => void
    autoaiOpenCreateBot?: () => void
    autoaiPermissionRequest?: (req: HostPermissionRequest) => void
    autoaiAuthSettled?: () => void
    /** 桌面 channel.ready / HTTP 刷新：写入 views 等贡献。 */
    autoaiApplyContributions?: (body: Record<string, unknown>) => void
    autoaiSessionMetaAttach?: (payload: {
      sessionId: string
      env: Record<string, string>
    }) => void
    autoaiSessionTitle?: (sessionId: string, title: string) => void
  }
}

export type HostWindowBridgeDeps = {
  setChat: (updater: (prev: HostChatState) => HostChatState) => void
  setLayout: (updater: (prev: HostTabLayout) => HostTabLayout) => void
  setAuthChecked: (checked: boolean) => void
  bindMainWithBot: (layout: HostTabLayout, sessionId: string) => HostTabLayout
  persistLayout: (next: HostTabLayout) => void
  win?: Window
  postNative?: (payload: Record<string, unknown>) => void
  nativeHost?: () => boolean
  redirectToLogin?: () => void
  hydrateAuthUser?: () => Promise<AuthUser | null>
  refreshContributions?: (force?: boolean) => Promise<void> | void
  applyEnvelope?: (data: unknown) => void
}

/**
 * 安装宿主窗口回调：登录/登出/聊天状态/信封/刷新 + authSettled/contributions。
 * 返回清理函数，卸载时把挂到 window 上的回调全部清空。
 */
export function installHostWindowBridge(deps: HostWindowBridgeDeps): () => void {
  const win = deps.win ?? window
  const post = deps.postNative ?? postNative
  const native = deps.nativeHost ?? isNativeHost
  const redirect = deps.redirectToLogin ?? redirectToLogin
  const hydrate = deps.hydrateAuthUser ?? hydrateAuthUser
  const refresh = deps.refreshContributions ?? refreshPluginContributions
  const applyEnvelope = deps.applyEnvelope ?? applyHostEnvelope

  win.autoaiAuthSettled = () => deps.setAuthChecked(true)
  win.autoaiApplyContributions = (body) => {
    applyPluginContributionsBody(body)
  }

  win.autoaiNeedLogin = (opened) => {
    clearCurrentAuthUser()
    win.autoaiAuthSettled?.()
    if (!native()) {
      redirect()
      return
    }
    deps.setChat((prev) => ({
      ...prev,
      browserLogin: !!opened,
      loggedIn: false,
      restoring: false,
      hasToken: false,
    }))
  }
  win.autoaiOffline = (message) => {
    win.autoaiAuthSettled?.()
    deps.setChat((prev) => ({
      ...prev,
      loggedIn: false,
      restoring: false,
      authMessage: String(message || '').trim(),
    }))
  }
  win.autoaiLoggedOut = () => {
    clearCurrentAuthUser()
    win.autoaiAuthSettled?.()
    deps.setChat((prev) => ({
      ...prev,
      loggedIn: false,
      restoring: false,
      hasToken: false,
      user: '',
      userName: '',
    }))
  }
  // 桌面：Rust on_ready 已确认身份，立刻写入并结束「进入工作台」；再异步拉 /api/auth/me 补全显示名。
  win.autoaiReady = (user) => {
    const uid = String(user || '').trim()
    if (native() && uid) {
      setCurrentAuthUser({ id: uid, user: uid, name: uid })
      win.autoaiAuthSettled?.()
      deps.setChat((prev) => ({
        ...prev,
        loggedIn: true,
        restoring: false,
        browserLogin: false,
        hasToken: true,
        authMessage: '',
        user: uid,
        userName: uid,
      }))
      void hydrate().then((me) => {
        if (!me) return
        const ident = authIdentityOf(me)
        deps.setChat((prev) => ({
          ...prev,
          user: ident.id,
          userName: ident.name || prev.userName,
        }))
      })
      return
    }
    void hydrate()
      .then((me) => {
        win.autoaiAuthSettled?.()
        if (!me) {
          redirect()
          return
        }
        const ident = authIdentityOf(me)
        deps.setChat((prev) => ({
          ...prev,
          loggedIn: true,
          restoring: false,
          browserLogin: false,
          hasToken: true,
          authMessage: '',
          user: ident.id,
          userName: ident.name || prev.userName,
        }))
      })
      .catch(() => {
        win.autoaiAuthSettled?.()
        redirect()
      })
  }
  win.autoaiChatState = (incoming) => {
    const incomingSid = String(incoming?.sessionId || '').trim()
    deps.setChat((prev) => {
      const next = { ...prev, ...(incoming || {}) }
      if (incoming && Object.prototype.hasOwnProperty.call(incoming, 'loggedIn') && !incoming.loggedIn) {
        clearCurrentAuthUser()
      }
      next.loggedIn = !!getCurrentAuthUserOrNull()
      const incomingAuth = String(incoming?.authMessage || '').trim()
      if (!incomingAuth && !next.loggedIn && prev.authMessage) {
        next.authMessage = prev.authMessage
      }
      next.bindTabKey = undefined
      return next
    })
    if (incomingSid) {
      // 主会话 sid：落到 mainSessionId，并按所属助手换架。
      deps.setLayout((prev) => {
        const next = syncActiveShelf(deps.bindMainWithBot(prev, incomingSid))
        if (next === prev) return prev
        deps.persistLayout(next)
        return next
      })
    }
  }
  win.autoaiChatError = (msg, sessionId) => {
    const text = String(msg || '出错了')
    const sid = String(sessionId || '').trim()
    if (sid) {
      chatSessions.get(sid)?.fail(text)
      return
    }
    deps.setChat((prev) =>
      getCurrentAuthUserOrNull() ? prev : { ...prev, authMessage: text },
    )
  }
  win.autoaiChatEnvelope = (data) => {
    applyEnvelope(data)
  }
  win.autoaiChatDetached = () => {
    chatSessions.detachAll()
  }
  win.autoaiRefreshHost = () => {
    void refresh(true)
  }
  post({ type: 'chatReady' })

  return () => {
    win.autoaiNeedLogin = undefined
    win.autoaiReady = undefined
    win.autoaiLoggedOut = undefined
    win.autoaiOffline = undefined
    win.autoaiChatState = undefined
    win.autoaiChatError = undefined
    win.autoaiChatEnvelope = undefined
    win.autoaiChatDetached = undefined
    win.autoaiRefreshHost = undefined
    win.autoaiAuthSettled = undefined
    win.autoaiApplyContributions = undefined
  }
}

/** 与 autoAIHostAppModel.authIdentity 相同口径（避免桥接模块依赖整个宿主模型）。 */
function authIdentityOf(user: AuthUser): { id: string; name: string } {
  const id = String(user.id || user.user || user.name || '').trim()
  const name = String(user.name || user.user || user.id || '').trim()
  return { id, name: name || id }
}

export type HostPermissionBridgeDeps = {
  pending: { current: Record<string, HostPermissionRequest> }
  mainSidRef: { current: string }
  setPerm: (value: HostPermissionRequest | null) => void
  postNative?: (payload: Record<string, unknown>) => void
  win?: Window
}

/** 安装 `window.autoaiPermissionRequest`：当前主会话立即弹窗，后台会话先入队。 */
export function installHostPermissionBridge(deps: HostPermissionBridgeDeps): () => void {
  const win = deps.win ?? window
  const post = deps.postNative ?? postNative
  win.autoaiPermissionRequest = (req) => {
    const next: HostPermissionRequest = {
      requestId: String(req.requestId || '').trim(),
      sessionId: String(req.sessionId || '').trim(),
      toolName: String(req.toolName || req.title || '').trim(),
      title: String(req.title || '').trim() || undefined,
      description: String(req.description || ''),
      input: req.input,
      acpRequestId: req.acpRequestId,
      expiresAt:
        String((req as { expiresAt?: unknown }).expiresAt || '').trim() || undefined,
    }
    if (!next.requestId) return
    const sid = next.sessionId
    if (sid) {
      deps.pending.current[sid] = next
    }
    // 仅当前主会话弹窗；后台会话先入队，切回时由 mainSid effect 呈现。
    const focused = deps.mainSidRef.current.trim()
    if (sid && focused && sid !== focused) {
      return
    }
    post({ type: 'permissionBlocking', blocking: true })
    deps.setPerm(next)
  }
  return () => {
    win.autoaiPermissionRequest = undefined
  }
}

export type HostSessionMetaBridgeDeps = {
  setBuckets: (updater: (prev: Record<string, SessionBucket>) => Record<string, SessionBucket>) => void
  setEnvReadyBySession: (updater: (prev: Record<string, boolean>) => Record<string, boolean>) => void
  win?: Window
}

/** 安装 `window.autoaiSessionMetaAttach`：合并会话 env 并把该会话标为 env 就绪。 */
export function installHostSessionMetaBridge(deps: HostSessionMetaBridgeDeps): () => void {
  const win = deps.win ?? window
  win.autoaiSessionMetaAttach = ({ sessionId, env }) => {
    const sid = String(sessionId || '').trim()
    if (!sid) return
    deps.setBuckets((prevBuckets) => {
      const cur = prevBuckets[sid] || emptyBucket()
      return {
        ...prevBuckets,
        [sid]: { ...cur, env: mergeFetchedSessionEnv(cur.env, env) },
      }
    })
    deps.setEnvReadyBySession((prev) => (prev[sid] ? prev : { ...prev, [sid]: true }))
  }
  return () => {
    win.autoaiSessionMetaAttach = undefined
  }
}
