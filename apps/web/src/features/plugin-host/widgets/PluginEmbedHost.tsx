/**
 * 内容页唯一壳：embed。
 * content.entry 为插件包内相对路径 → iframe 加载插件源（WS_PLUGIN_ORIGIN）上的签名地址，
 * 插件页与主站不同源，只能经宿主 RPC（@auto-ai/plugin-sdk 协议）按内核授予的 grants 使用平台能力。
 */
import { useEffect, useRef, useState } from 'react'
import { PROTOCOL_VERSION, type HostContext, type RpcPush, type StreamEvent } from '@auto-ai/plugin-sdk/protocol'
import type { PluginViewContribution } from '@/features/plugins/contributionHost'
import {
  getPluginContributionsSnapshot,
  pluginVisibleSessionEnv,
  withTerminal,
} from '@/features/plugins/contributionHost'
import { parseApiResponse } from '@/shared/api'
import { EmptyState, useToast } from '@/shared/ui'
import type { ContentContext } from '../contentFetch'
import { subscribePluginCalls } from '../pluginCalls'
import { subscribeFilesNavigate, takeFilesNavigate, type FilesNavigate } from '../pendingFilesNavigate'
import { PluginStreamRelay } from '../pluginBridge'
import { serveHostRequest, type HostSession } from '../hostRpc'
import { HOST_HANDLERS } from '../hostHandlers'
import { contextSync } from '../pluginEmbedEnv'
import { pluginFrameLoadFailureText } from './pluginFrameLoadFailureText'


function filesNavigatePush(nav: FilesNavigate): { file?: string; line?: number; dir?: string } {
  if (nav.kind === 'open') {
    return nav.line != null && nav.line > 0 ? { file: nav.file, line: nav.line } : { file: nav.file }
  }
  return { dir: nav.dir }
}

type PluginEmbedHostProps = {
  tabKey: string
  view: PluginViewContribution
  ctx: ContentContext
  /** 本页签是否为当前可见激活页；变化后推 context.visible，远控据此 stop / start。 */
  active?: boolean
  /** 插件页写会话 env（env.set）；以 view.plugin 为调用方写入，服务端按键归属校验。 */
  onEnvPatch?: (patch: Record<string, string>, caller: string) => Promise<void>
  /** 接收哪个 view 的插件调用：页签为自身 view id，悬浮面板为其声明的 view。 */
  callView: string
  /** 插件上报页面内容高度（ui.resize）。 */
  onResize?: (height: number) => void
}

type PluginFrame = { url: string; origin: string }

/** 向服务端换取插件源上的签名页面地址（页面文件取自该页签会话绑定终端上的插件）。 */
async function fetchPluginFrame(pluginId: string, entry: string, terminalId: string): Promise<PluginFrame> {
  const params = new URLSearchParams({ entry: entry.replace(/^\.\//, '') })
  const res = await fetch(withTerminal(`/api/plugins/${encodeURIComponent(pluginId)}/view?${params.toString()}`, terminalId), {
    credentials: 'include',
    cache: 'no-store',
  })
  const data = await parseApiResponse<{ url?: string; origin?: string }>(res)
  const url = String(data?.url || '')
  const origin = String(data?.origin || '')
  if (!url || !origin) throw new Error('插件页面地址缺失')
  return { url, origin }
}

function sessionEnv(ctx: ContentContext): Record<string, string> {
  return (ctx.env && typeof ctx.env === 'object' ? ctx.env : {}) as Record<string, string>
}

/** 运行时工作空间终端（现取现用）；切会话只推 context，不据此重载 iframe。 */
function tabTerminal(ctx: ContentContext): string {
  return String(sessionEnv(ctx).WS_WORKSPACE_DEVICE || '').trim()
}

function hostContext(ctx: ContentContext, plugin: string, view: string, tabKey: string, visible: boolean): HostContext {
  return {
    plugin,
    view,
    sessionId: String(ctx.sessionId || ''),
    tabKey: String(tabKey || ''),
    env: pluginVisibleSessionEnv(getPluginContributionsSnapshot(), plugin, sessionEnv(ctx)),
    visible,
  }
}

/** 二进制帧经 transfer 零拷贝交给插件页，避免多路远控时主线程结构化克隆打满。 */
function postStreamToPlugin(win: Window, origin: string, ev: StreamEvent): void {
  const msg = { v: PROTOCOL_VERSION, event: 'stream', data: ev } satisfies RpcPush
  if (ev.data instanceof ArrayBuffer) {
    win.postMessage(msg, origin, [ev.data])
    return
  }
  win.postMessage(msg, origin)
}

export function PluginEmbedHost({
  tabKey,
  view,
  ctx,
  active = true,
  onEnvPatch,
  callView,
  onResize,
}: PluginEmbedHostProps) {
  const iframeRef = useRef<HTMLIFrameElement | null>(null)
  const ctxRef = useRef(ctx)
  ctxRef.current = ctx
  const activeRef = useRef(active)
  activeRef.current = active
  const onEnvPatchRef = useRef(onEnvPatch)
  onEnvPatchRef.current = onEnvPatch
  const onResizeRef = useRef(onResize)
  onResizeRef.current = onResize
  const grantsRef = useRef(view.grants)
  grantsRef.current = view.grants
  const toast = useToast()
  const entry = String(view.content?.entry || '').trim()
  const terminal = tabTerminal(ctx)
    const [frame, setFrame] = useState<PluginFrame | null>(null)
  const [frameError, setFrameError] = useState('')
  const [frameReload, setFrameReload] = useState(0)
  const pluginOrigin = frame?.origin || ''
  /** 首次换到签名页用的终端；全局页签切会话后沿用，避免 iframe 重载。 */
  const loadTerminalRef = useRef('')
  /** host.hello 时固化的 HostContext；之后把 env / visible 变更合并进去并下推。 */
  const helloCtxRef = useRef<HostContext | null>(null)

  useEffect(() => {
    setFrame(null)
    setFrameError('')
    loadTerminalRef.current = ''
    helloCtxRef.current = null
  }, [view.pluginId, entry])

  useEffect(() => {
    if (!entry || !view.pluginId || frame) return
    const term = loadTerminalRef.current || terminal
    if (!term) return
    loadTerminalRef.current = term
    let cancelled = false
    fetchPluginFrame(view.pluginId, entry, term)
      .then((next) => {
        if (!cancelled) setFrame(next)
      })
            .catch((err: unknown) => {
        if (!cancelled) setFrameError(pluginFrameLoadFailureText(err))
      })
    return () => {
      cancelled = true
    }
  }, [view.pluginId, entry, terminal, frame, frameReload])

  /** 只向插件源投递：iframe 被导航到别处时消息不会泄露。 */
  const postToPlugin = (msg: unknown, transfer?: Transferable[]) => {
    if (!pluginOrigin) return
    const win = iframeRef.current?.contentWindow
    if (!win) return
    if (transfer?.length) win.postMessage(msg, pluginOrigin, transfer)
    else win.postMessage(msg, pluginOrigin)
  }
  const postRef = useRef(postToPlugin)
  postRef.current = postToPlugin

  useEffect(() => {
    if (!pluginOrigin) return
    const post = (msg: unknown) => postRef.current(msg)
    const push: HostSession['push'] = (event, data) => {
      if (event === 'stream') {
        const ev = data as StreamEvent
        const win = iframeRef.current?.contentWindow
        if (!win) return
        postStreamToPlugin(win, pluginOrigin, ev)
        return
      }
      post({ v: PROTOCOL_VERSION, event, data } satisfies RpcPush)
    }
    const relay = new PluginStreamRelay((ev) => push('stream', ev))
    const session: HostSession = {
      plugin: view.plugin,
      view: callView,
      tabKey,
      grants: () => grantsRef.current || [],
      sessionId: () => String(ctxRef.current.sessionId || '').trim(),
      sessionEnv: () => sessionEnv(ctxRef.current),
      context: () => {
        if (!helloCtxRef.current) {
          helloCtxRef.current = hostContext(
            ctxRef.current,
            view.plugin,
            callView,
            tabKey,
            activeRef.current,
          )
        }
        return helloCtxRef.current
      },
      relay,
      toast: (message, level) => {
        if (level === 'error') toast.error(message)
        else if (level === 'warn') toast.warn(message)
        else if (level === 'success') toast.success(message)
        else toast.info(message)
      },
      resize: (height) => onResizeRef.current?.(height),
      patchEnv: async (patch) => {
        const apply = onEnvPatchRef.current
        if (!apply) throw new Error('该页面不能写会话环境')
        await apply(patch, view.plugin)
      },
      push,
    }
    const onMessage = (ev: MessageEvent) => {
      const win = iframeRef.current?.contentWindow
      if (!win || ev.source !== win || ev.origin !== pluginOrigin) return
      serveHostRequest(ev.data, session, (msg, transfer) => postRef.current(msg, transfer), HOST_HANDLERS)
    }
    const onPageHide = () => relay.dispose()
    window.addEventListener('message', onMessage)
    window.addEventListener('pagehide', onPageHide)
    return () => {
      window.removeEventListener('message', onMessage)
      window.removeEventListener('pagehide', onPageHide)
      relay.dispose()
    }
  }, [toast, view.plugin, callView, pluginOrigin, tabKey])

  // 表单等仍可能推 call；打开文件改走本窗 files.navigate。
  useEffect(() => {
    const sid = String(ctx.sessionId || '').trim()
    if (!sid || !callView) return
    return subscribePluginCalls((callSid, ev) => {
      if (callSid !== sid || ev.plugin !== view.plugin || ev.view !== callView) return
      postRef.current({ v: PROTOCOL_VERSION, event: 'call', data: ev } satisfies RpcPush)
    })
  }, [ctx.sessionId, view.plugin, callView])

  // 本窗打开文件 / 展开目录：挂载时 take pending，运行中订阅即时推送。
  useEffect(() => {
    if (view.plugin !== 'files' || callView !== 'editor' || !pluginOrigin) return
    const pushNav = (nav: FilesNavigate) => {
      postRef.current({
        v: PROTOCOL_VERSION,
        event: 'files.navigate',
        data: filesNavigatePush(nav),
      } satisfies RpcPush)
    }
    const pending = takeFilesNavigate()
    if (pending) pushNav(pending)
    return subscribeFilesNavigate((nav) => pushNav(nav))
  }, [view.plugin, callView, pluginOrigin, frame?.url])

  // hello 之后上下文变化都下推：切会话推整份 context（sessionId 与随会话变化的 env），
  // 同会话内 env 变更推 env.changed，页签激活态变更推 context.visible。
  // 插件页按自身机制决定刷新哪些数据（文件树按 sessionId、命令行按会话主机变量重连、远控按设备切流）。
  useEffect(() => {
    const frozen = helloCtxRef.current
    if (!pluginOrigin || !frozen) return
    const next = hostContext(ctx, view.plugin, callView, tabKey, active)
    const { context, pushes } = contextSync(frozen, next)
    if (!pushes.length) return
    helloCtxRef.current = context
    for (const item of pushes) {
      postRef.current({ v: PROTOCOL_VERSION, event: item.event, data: item.data })
    }
  }, [ctx.sessionId, ctx.env, active, pluginOrigin, view.plugin, callView, tabKey])

  if (!entry || !view.pluginId) {
    return <EmptyState>embed 缺少 content.entry 或 pluginId</EmptyState>
  }
    if (frameError) {
    return (
      <EmptyState
        variant="error"
        onClick={() => {
          setFrameError('')
          setFrame(null)
          setFrameReload((n) => n + 1)
        }}
      >
        {frameError}（点击重试）
      </EmptyState>
    )
  }
  if (!frame) {
    return <EmptyState>插件页面加载中…</EmptyState>
  }

  return (
    <div className="plugin-embed-host">
      <iframe
        key={frame.url}
        ref={iframeRef}
        title={view.title || view.id}
        className="plugin-embed-frame"
        src={frame.url}
        sandbox="allow-scripts allow-forms allow-downloads allow-same-origin"
        style={{
          width: '100%',
          height: '100%',
          border: 0,
          display: 'block',
          background: 'transparent',
          flex: 1,
          minHeight: 0,
        }}
        allow="clipboard-read; clipboard-write"
      />
    </div>
  )
}
