/**
 * 网页宿主运行时：无 WKWebView 时补上 Native 契约
 *（login / logout / task / abort / chatReady）。
 */

import {
  authStartUrl,
  hydrateAuthUser,
  logout,
  type AuthProviderId,
} from '@/shared/auth'
import { setCurrentAuthUser, clearCurrentAuthUser } from '@/shared/authRuntime'
import type { AuthUser } from '@/shared/types'
import {
  setCurrentSessionId,
} from '@/features/workbench/WorkbenchRuntime'
import { applyPluginContributionsBody } from '@/features/plugins/contributionHost'
import { setHostPermissionSender } from './hostPermission'
import { dispatchPluginActionProgress, dispatchPluginActionResult, rejectPendingPluginActions } from './pluginFetch'
import { setGatewayFrameSender } from './gatewayFrame'
import { applyHostEnvelope } from './hostEnvelope'
import { chatStreamErrorText } from './chatStreamErrorText'
import { hostChannelActionFailureText } from './webHostRuntimeFailureText'
import { chatSessions } from '@/features/chat/session/chatSessions'
import { notifyEventFailed } from './pluginEvents'
import { nativeBridgeMessage, registerWebNativeHandler, type NativePayload, isNativeHost } from './native'
import { redirectToLogin } from '@/shared/loginRedirect'
import type { HostChatState } from './widgets/HostChat'
import {
  RECONNECT_MAX_MS,
  RECONNECT_MIN_MS,
  asRecord,
  defaultWebSocketUrl,
  nextReconnectDelay,
  trim,
  userIdOf,
  userNameOf,
} from './webHostRuntimeModel'

function pushChatState(partial: HostChatState): void {
  window.autoaiChatState?.(partial)
}

function pushChatError(message: string, sessionId?: string): void {
  window.autoaiChatError?.(message, sessionId)
}

/** 断线重连退避：1s 起步，翻倍到 15s 封顶。 */
class WebHostRuntime {
  private user: AuthUser | null = null
  /** 页面订阅的会话；channel.ready 之后逐个向服务端 listen。 */
  private readonly watchedSessionIds = new Set<string>()
  private channelReady = false
  private ws: WebSocket | null = null
  private pendingPrompt = ''
  private pendingPromptSid = ''
  /** 通道未就绪时暂存的上行帧（plugin.action 等），channel.ready 后按序发出。 */
  private pendingFrames: Record<string, unknown>[] = []
  private started = false
  private loggedOut = false
  private reconnectDelay = RECONNECT_MIN_MS
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private pendingBindTabKey = ''

  handle(payload: NativePayload): void {
    const type = trim(payload.type)
    switch (type) {
      case 'chatReady':
        void this.chatReady()
        break
      case 'login':
        this.login(trim(payload.provider) as AuthProviderId | '')
        break
      case 'logout':
        this.logout()
        break
      case 'windowDrag':
        break
      case 'switchSession':
        void this.switchToSession(trim(payload.sessionId))
        break
      case 'listen':
        this.listen(trim(payload.sessionId))
        break
      case 'unlisten':
        this.unlisten(trim(payload.sessionId))
        break
      case 'newSession':
        // 产品只剩助手：普通会话入口改为打开新建助手。
        window.autoaiOpenCreateBot?.()
        break
      case 'task':
        this.sendPrompt(trim(payload.text), trim(payload.sessionId))
        break
      case 'abort':
        this.abort(trim(payload.sessionId))
        break
      case 'permissionResponse':
      case 'permission.response':
        this.sendPermissionResponse(payload)
        break
      default:
        break
    }
  }

  private sendPermissionResponse(payload: NativePayload): void {
    try {
      const updatedInput =
        payload.updatedInput && typeof payload.updatedInput === 'object'
          ? payload.updatedInput
          : undefined
      this.sendWs({
        type: 'permission.response',
        sessionId: trim(payload.sessionId),
        requestId: trim(payload.requestId),
        behavior: trim(payload.behavior) || 'deny',
        toolName: trim(payload.toolName),
        ...(trim(payload.acpRequestId) ? { acpRequestId: trim(payload.acpRequestId) } : {}),
        ...(updatedInput ? { updatedInput } : {}),
      })
    } catch (err) {
      pushChatError(hostChannelActionFailureText('permission', err))
    }
  }

  private login(provider: AuthProviderId | ''): void {
    const id: AuthProviderId = provider === 'google' ? 'google' : 'sso'
    const url = new URL(authStartUrl(id))
    url.searchParams.set('redirect', '/')
    window.location.assign(url.toString())
  }

  /** 退出登录：断开会话 WebSocket，调网关登出接口后回到登录页。 */
  private logout(): void {
    this.loggedOut = true
    this.closeSocket()
    void logout()
  }

  /** 订阅会话：登记并上行 listen；未就绪时 sendWs 排队，channel.ready 再发。 */
  private listen(sessionId: string): void {
    const sid = trim(sessionId)
    if (!sid) return
    this.watchedSessionIds.add(sid)
    this.sendWatch(sid)
  }

  private unlisten(sessionId: string): void {
    const sid = trim(sessionId)
    if (!sid) return
    this.watchedSessionIds.delete(sid)
    this.sendWs({ type: 'unlisten', sessionId: sid })
  }

  /** 上行 listen；userId 可空（网关用 Cookie 属主）。走 sendWs 排队，不在本地静默丢掉。 */
  private sendWatch(sessionId: string): void {
    const sid = trim(sessionId)
    if (!sid) return
    const uid = this.user ? userIdOf(this.user) : ''
    const frame: Record<string, unknown> = { type: 'listen', sessionId: sid }
    if (uid) frame.userId = uid
    this.sendWs(frame)
  }

  private identityState(extra: HostChatState = {}): HostChatState {
    const uid = this.user ? userIdOf(this.user) : ''
    const name = this.user ? userNameOf(this.user) : ''
    return {
      user: uid,
      userName: name,
      loggedIn: !!uid,
      hasToken: true,
      restoring: false,
      authMessage: '',
      ...(this.pendingBindTabKey ? { bindTabKey: this.pendingBindTabKey } : {}),
      ...extra,
    }
  }

  private async switchToSession(sessionId: string, bindTabKey?: string): Promise<void> {
    const sid = trim(sessionId)
    if (!sid || !this.user) return
    const bind = trim(bindTabKey)
    this.pendingBindTabKey = bind
    setCurrentSessionId(sid)
    pushChatState(this.identityState({ sessionId: sid }))
    this.pendingBindTabKey = ''
  }

  /**
   * 网页登录态：只认 Cookie（/api/auth/me）。
   * WebSocket：握手仍带 Cookie，channel.ready 表示通道就绪并下发贡献；不决定登出。
   */
  private async chatReady(): Promise<void> {
    if (this.started) {
      if (this.user) pushChatState(this.identityState())
      return
    }
    this.started = true
    pushChatState({
      loggedIn: false,
      hasToken: true,
      restoring: true,
    })
    if (!isNativeHost()) {
      const ok = await this.settleWebSession('enter')
      if (!ok) return
    }
    this.ensureSharedSocket()
  }

  /**
   * 用 Cookie 确认网页会话。
   * - enter：进页结算登录态
   * - recheck：通道断开后复核；会话仍在则保持工作台
   * 无会话则去登录页。返回是否已登录。
   */
  private async settleWebSession(phase: 'enter' | 'recheck'): Promise<boolean> {
    try {
      const me = await hydrateAuthUser()
      if (!me) {
        this.user = null
        clearCurrentAuthUser()
        pushChatState({
          loggedIn: false,
          hasToken: false,
          restoring: false,
          sessionId: '',
        })
        window.autoaiAuthSettled?.()
        redirectToLogin()
        return false
      }
      this.user = me
      pushChatState(
        this.identityState({
          loggedIn: true,
          restoring: phase === 'enter',
          hasToken: true,
          authMessage: '',
        }),
      )
      if (phase === 'enter') {
        window.autoaiAuthSettled?.()
      }
      // 登录态晚于首轮 listen 时补发，避免 watched 有 sid、服务端未订。
      if (this.channelReady) this.resendListens()
      return true
    } catch {
      this.user = null
      clearCurrentAuthUser()
      pushChatState({
        loggedIn: false,
        hasToken: false,
        restoring: false,
        sessionId: '',
      })
      window.autoaiAuthSettled?.()
      redirectToLogin()
      return false
    }
  }

  private buildSocketUrl(): string {
    const url = new URL(defaultWebSocketUrl())
    const uid = this.user ? userIdOf(this.user) : ''
    if (uid) {
      url.searchParams.set('userId', uid)
    }
    return url.toString()
  }

  private hasLiveSocket(): boolean {
    const state = this.ws?.readyState
    return state === WebSocket.CONNECTING || state === WebSocket.OPEN
  }

  /** 只建连；listen 在 channel.ready 之后发。 */
  private ensureSharedSocket(): void {
    if (this.channelReady && this.ws?.readyState === WebSocket.OPEN) return
    if (this.hasLiveSocket()) return
    this.openSocket()
  }

  /** 断线后按退避重连；channel.ready 后重新 listen，附着快照校正各会话状态。 */
  private scheduleReconnect(): void {
    if (this.loggedOut || this.reconnectTimer) return
    const delay = this.reconnectDelay
    this.reconnectDelay = nextReconnectDelay(delay, RECONNECT_MIN_MS, RECONNECT_MAX_MS)
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      this.ensureSharedSocket()
    }, delay)
  }

  private openSocket(): void {
    this.closeSocket()
    this.channelReady = false
    let next: WebSocket
    try {
      next = new WebSocket(this.buildSocketUrl())
    } catch (err) {
      pushChatError(hostChannelActionFailureText('connect', err))
      return
    }
    this.ws = next
    next.onopen = () => {
      if (this.ws !== next) return
    }
    next.onclose = () => {
      if (this.ws !== next) return
      this.ws = null
      this.pendingFrames = []
      rejectPendingPluginActions('Host WebSocket 已断开，插件动作未完成')
      this.channelReady = false
      chatSessions.detachAll()
      if (this.loggedOut) return
      // 通道断开 ≠ 登出：先按 Cookie 确认会话，会话仍在则重连。
      if (!isNativeHost()) {
        void this.settleWebSession('recheck').then((ok) => {
          if (ok) this.scheduleReconnect()
        })
        return
      }
      if (this.user) {
        this.scheduleReconnect()
      }
    }
    next.onerror = () => {
      if (this.ws !== next) return
    }
    next.onmessage = (ev) => {
      if (this.ws !== next) return
      this.handleEnvelope(String(ev.data || ''))
    }
  }

  private closeSocket(): void {
    if (!this.ws) return
    try {
      this.ws.close()
    } catch {
      /* ignore */
    }
    this.ws = null
    this.pendingFrames = []
    rejectPendingPluginActions('Host WebSocket 已断开，插件动作未完成')
  }

  /** 主 /ws 发一帧；未就绪则排队并建连，channel.ready 后发出。 */
  sendWs(payload: Record<string, unknown>): void {
    if (this.channelReady && this.ws?.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(payload))
      return
    }
    this.pendingFrames.push(payload)
    this.ensureSharedSocket()
  }

  private flushPendingFrames(): void {
    const sock = this.ws
    if (!this.channelReady || !sock || sock.readyState !== WebSocket.OPEN) return
    const frames = this.pendingFrames
    this.pendingFrames = []
    for (const frame of frames) {
      try {
        sock.send(JSON.stringify(frame))
      } catch {
        this.pendingFrames.unshift(frame)
        return
      }
    }
  }

  private envelopeSessionId(obj: Record<string, unknown>, payload: Record<string, unknown>): string {
    return trim(obj.sessionId) || trim(payload.sessionId)
  }

  private isForeignSession(obj: Record<string, unknown>, payload: Record<string, unknown>): boolean {
    const sid = this.envelopeSessionId(obj, payload)
    if (!sid) return true
    return !this.watchedSessionIds.has(sid)
  }

  private resendListens(): void {
    if (!this.user) return
    for (const sid of this.watchedSessionIds) this.sendWatch(sid)
  }

  private handleEnvelope(raw: string): void {
    let obj: Record<string, unknown>
    try {
      const parsed = JSON.parse(raw) as unknown
      obj = asRecord(parsed)
    } catch {
      return
    }
    const type = trim(obj.type)
    const payload = asRecord(obj.data)

    if (obj.error === true) {
      const errSid = this.envelopeSessionId(obj, payload)
      if (!errSid || this.isForeignSession(obj, payload)) return
      pushChatError(chatStreamErrorText(trim(obj.message) || '会话错误'), errSid)
      return
    }
    if (type === 'channel.ready') {
      // 通道就绪：下发贡献；可刷新展示名。登录态已由 Cookie/原生确定。
      this.channelReady = true
      this.reconnectDelay = RECONNECT_MIN_MS
      const userObj = asRecord(payload.user)
      const uid = trim(userObj.id) || trim(userObj.user) || trim(payload.userId)
      if (uid) {
        const me: AuthUser = {
          ...userObj,
          id: uid,
          user: trim(userObj.user) || uid,
          name: trim(userObj.name) || uid,
        }
        this.user = me
        setCurrentAuthUser(me)
      }
      const contrib = asRecord(payload.contributions)
      if (Object.keys(contrib).length > 0) {
        applyPluginContributionsBody(contrib)
      }
      if (this.user) {
        pushChatState(
          this.identityState({
            loggedIn: true,
            restoring: false,
            hasToken: true,
            authMessage: '',
          }),
        )
      }
      window.autoaiAuthSettled?.()
      this.resendListens()
      this.flushPendingFrames()
      return
    }
    if (type === 'plugin.action.progress') {
      dispatchPluginActionProgress({
        requestId: trim(obj.requestId),
        chunk: typeof (obj as Record<string, unknown>).chunk === 'string' ? String((obj as Record<string, unknown>).chunk) : '',
      })
      return
    }
    if (type === 'plugin.action.result') {
      dispatchPluginActionResult({
        requestId: trim(obj.requestId),
        ok: obj.ok !== false,
        data: (obj as Record<string, unknown>).data,
        error: trim(obj.error),
      })
      return
    }
    const sid = this.envelopeSessionId(obj, payload)
    // 会话环境变更按属主投递：未 listen 的会话（新建会话在底栏选字段）也要落到 bucket。
    if (type === 'session.env.changed') {
      if (sid) applyHostEnvelope(obj)
      return
    }
    if (this.isForeignSession(obj, payload)) return
    switch (type) {
      case 'event.failed':
        notifyEventFailed(payload)
        return
      case 'permission.request':
        window.autoaiPermissionRequest?.({
          requestId: trim(payload.requestId),
          sessionId: sid,
          toolName: trim(payload.toolName) || trim(payload.title),
          title: trim(payload.title) || undefined,
          description: trim(payload.description),
          input: payload.input,
          acpRequestId: trim(payload.acpRequestId) || undefined,
          expiresAt: trim(payload.expiresAt) || undefined,
        })
        return
      case 'session.ready':
        applyHostEnvelope(obj)
        if (this.pendingPrompt && (!this.pendingPromptSid || this.pendingPromptSid === sid)) {
          const text = this.pendingPrompt
          this.pendingPrompt = ''
          this.pendingPromptSid = ''
          this.dispatchPrompt(text, sid)
        }
        return
      default:
        applyHostEnvelope(obj)
    }
  }

  private sendPrompt(text: string, sessionId?: string): void {
    const trimmed = trim(text)
    const target = trim(sessionId)
    if (!trimmed || !target) return
    this.listen(target)
    if (this.channelReady && this.ws?.readyState === WebSocket.OPEN) {
      this.dispatchPrompt(trimmed, target)
      return
    }
    this.pendingPrompt = trimmed
    this.pendingPromptSid = target
    this.ensureSharedSocket()
  }

  private dispatchPrompt(text: string, sessionId: string): void {
    const sid = trim(sessionId)
    if (!sid) return
    try {
      this.sendWs({ type: 'prompt', sessionId: sid, text })
    } catch (err) {
      pushChatError(hostChannelActionFailureText('send', err), sid)
    }
  }

  private abort(sessionId: string): void {
    const sid = trim(sessionId)
    if (!sid || !this.ws || this.ws.readyState !== WebSocket.OPEN) return
    try {
      this.sendWs({ type: 'abort', sessionId: sid })
    } catch {
      /* ignore */
    }
  }
}

const runtime = new WebHostRuntime()

registerWebNativeHandler((payload) => runtime.handle(payload))
setHostPermissionSender((payload) => {
  runtime.handle(nativeBridgeMessage('permissionResponse', payload))
})
setGatewayFrameSender((frame) => runtime.sendWs(frame))

/** 供 WorkPage 显式引入，确保网页侧注册桥。 */
export function installWebHostRuntime(): void {
  registerWebNativeHandler((payload) => runtime.handle(payload))
}
