/**
 * 宿主方法实现：每个协议方法一个 handler，能力判定已在 serveHostRequest 完成。
 * 入参来自独立源 iframe，handler 按协议类型逐字段规整后再用。
 */
import { METHOD_CAPABILITY, PROTOCOL_VERSION, methodAllowed, type HostMethod, type ToastLevel } from '@auto-ai/plugin-sdk/protocol'
import { contributionsBot, refreshPluginContributions } from '@/features/plugins/contributionHost'
import { apiUrl, parseApiResponse } from '@/shared/api'
import type { HostHandlers, HostSession } from './hostRpc'
import { HostRpcError } from './hostRpc'
import { runPluginApi } from './pluginBridge'
import { listPluginCallsForView } from './pluginCalls'
import { runPluginAction } from './pluginFetch'
import { emitEvent } from './pluginEvents'
import { openFileInThisWindow, revealFolderInThisWindow } from './filesNavigateUi'
import { bumpUserEnv } from './userEnvRevision'
import { fetchHostTerminals } from './hostTerminalsApi'
import { bridgeOpenRemote } from './workspaceHostBridge'
import { requestDirectory } from '@/shared/ui'
import { workspaceDirSource, workspaceOps, type WorkspaceScope } from './workspaceBridge'

function text(v: unknown): string {
  return typeof v === 'string' ? v.trim() : ''
}

function record(v: unknown): Record<string, unknown> {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {}
}

function stringRecord(v: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [k, val] of Object.entries(record(v))) {
    const key = k.trim()
    if (key) out[key] = String(val ?? '')
  }
  return out
}

function requireText(v: unknown, name: string): string {
  const s = text(v)
  if (!s) throw new HostRpcError(`${name} 必填`, 'bad_params')
  return s
}

function sessionIdOf(s: HostSession): string {
  const sid = s.sessionId()
  if (!sid) throw new HostRpcError('会话未就绪', 'no_session')
  return sid
}

function callViewOf(s: HostSession): string {
  if (!s.view) throw new HostRpcError('该面板没有声明 view，不接收插件调用', 'no_view')
  return s.view
}

function deviceOf(s: HostSession): string {
  const id = text(s.sessionEnv().WS_WORKSPACE_DEVICE)
  if (!id) throw new HostRpcError('会话 env 缺少 WS_WORKSPACE_DEVICE', 'no_device')
  return id
}

function scopeOf(s: HostSession, cwd: unknown): WorkspaceScope {
  return {
    sessionId: text(s.sessionId()),
    cwd: typeof cwd === 'string' ? cwd.trim() : text(s.sessionEnv().CWD),
    device: text(s.sessionEnv().WS_WORKSPACE_DEVICE),
  }
}

/** 插件页所属助手：设置弹窗打开时用弹窗里的助手，否则用当前助手。 */
function botIdOfSession(_s: HostSession): string {
  const id = contributionsBot()
  if (!id) throw new HostRpcError('助手未就绪', 'no_bot')
  return id
}

function botQuery(s: HostSession): string {
  return 'bot=' + encodeURIComponent(botIdOfSession(s))
}

function putSessionBlobHttp(
  sessionId: string,
  body: FormData,
  onProgress: (done: number, total: number) => void,
): Promise<Record<string, unknown>> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', apiUrl('/api/session/blobs?sessionId=' + encodeURIComponent(sessionId)))
    xhr.withCredentials = true
    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable) onProgress(ev.loaded, ev.total)
    }
    xhr.onload = () => {
      let parsed: Record<string, unknown> = {}
      try {
        parsed = record(JSON.parse(xhr.responseText || '{}'))
      } catch {
        parsed = {}
      }
      if (parsed.error === true || xhr.status < 200 || xhr.status >= 300) {
        reject(new HostRpcError(text(parsed.message) || 'HTTP ' + xhr.status, 'bad_response'))
        return
      }
      resolve(record(parsed.data))
    }
    xhr.onerror = () => reject(new HostRpcError('文件交到工作环境失败', 'network'))
    xhr.send(body)
  })
}

async function postJson(path: string, body: unknown): Promise<Record<string, unknown>> {
  const res = await fetch(path, {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  return record(await parseApiResponse<Record<string, unknown>>(res))
}

const TOAST_LEVELS: readonly ToastLevel[] = ['info', 'success', 'warn', 'error']

export const HOST_HANDLERS: HostHandlers = {
  'host.hello': (_p, s) => {
    const grants = s.grants()
    const methods = (Object.keys(METHOD_CAPABILITY) as HostMethod[]).filter((m) => methodAllowed(m, grants))
    return { v: PROTOCOL_VERSION, methods, grants, context: s.context() }
  },

  'ui.toast': (p, s) => {
    const level = TOAST_LEVELS.includes(p.level as ToastLevel) ? (p.level as ToastLevel) : 'info'
    s.toast(requireText(p.message, 'message'), level)
    return null
  },

  /** 兼容插件 SDK；未保存态由插件页自己画，宿主页签不再展示。 */
  'ui.dirty': () => null,

  'ui.resize': (p, s) => {
    const height = Number(p.height)
    if (!Number.isFinite(height) || height <= 0) throw new HostRpcError('height 须为正数', 'bad_params')
    s.resize(height)
    return null
  },

  'env.set': async (p, s) => {
    const patch = stringRecord(p.env)
    if (Object.keys(patch).length === 0) throw new HostRpcError('env 为空', 'bad_params')
    await s.patchEnv(patch)
    return null
  },

  'event.emit': async (p, s) => {
    const event = requireText(p.event, 'event')
    const mode = p.mode === 'notify' ? 'notify' : 'request'
    const payload = record(p.payload)
    const sid = s.sessionId()
    // 人机打开文件/目录：本窗开页签并本地投递（不经 plugin.call 扇出）。
    if (mode === 'request' && event === 'file.open') {
      const lineRaw = payload.line
      const line = typeof lineRaw === 'number' ? lineRaw : Number(lineRaw)
      return openFileInThisWindow(String(payload.file || ''), Number.isFinite(line) && line > 0 ? line : undefined, sid)
    }
    if (mode === 'request' && event === 'folder.open') {
      return revealFolderInThisWindow(String(payload.dir || ''), sid)
    }
    return emitEvent(event, payload, { mode, sessionId: sid })
  },

  'session.blob.put': async (p, s) => {
    const file = p.file
    if (!(file instanceof Blob)) throw new HostRpcError('file 必填', 'bad_params')
    if (file.size > 512 * 1024 * 1024) throw new HostRpcError('文件超过 512MB', 'too_large')
    const name = text(p.name) || (file instanceof File ? file.name.trim() : '') || 'upload.bin'
    const body = new FormData()
    body.append('file', file, name)
    const row = await putSessionBlobHttp(sessionIdOf(s), body, (done, total) => {
      s.push('session.blob.progress', { done, total })
    })
    const id = text(row.id)
    if (!id) throw new HostRpcError('网关未返回文件 id', 'bad_response')
    const bytes = Number(row.bytes)
    return { id, bytes: Number.isFinite(bytes) ? bytes : file.size, name: text(row.name) || name }
  },

  'action.run': async (p, s) => {
    const action = requireText(p.action, 'action')
    const plugin = text(p.plugin) || s.plugin
    const body = await runPluginAction({
      sessionId: s.sessionId(),
      caller: s.plugin,
      plugin,
      action,
      input: p.input === undefined ? undefined : record(p.input),
      onProgress: (chunk) => s.push('action.progress', { action, chunk }),
    })
    bumpUserEnv(plugin)
    return record(body)
  },

  'workspace.list': (p, s) => workspaceOps.list(p, scopeOf(s, p.cwd)),
  'workspace.read': (p, s) => workspaceOps.read(p, scopeOf(s, p.cwd)),
  'workspace.readBlob': (p, s) => workspaceOps.readBlob(p, scopeOf(s, p.cwd)),
  'workspace.write': (p, s) => workspaceOps.write(p, scopeOf(s, p.cwd)),
  'workspace.mkdir': (p, s) => workspaceOps.mkdir(p, scopeOf(s, p.cwd)),
  'workspace.delete': (p, s) => workspaceOps.delete(p, scopeOf(s, p.cwd)),
  'workspace.search': (p, s) => workspaceOps.search(p, scopeOf(s, p.cwd)),
  'workspace.pickDir': async (p, s) => ({
    dir: await requestDirectory({
      title: text(p.title) || undefined,
      current: text(p.current),
      source: workspaceDirSource(scopeOf(s, '.')),
    }),
  }),

  'calls.list': (_p, s) => listPluginCallsForView(sessionIdOf(s), s.plugin, callViewOf(s)),

  'terminals.list': async (_p, s) => {
    const { terminals: rows, seeding } = await fetchHostTerminals(botIdOfSession(s))
    const fromSession = text(s.sessionEnv().WS_WORKSPACE_DEVICE)
    return {
      current: fromSession || '',
      seeding,
      terminals: rows.map((row) => ({
        id: row.id,
        label: row.label || row.displayName || row.id,
        displayName: row.displayName || row.label || row.id,
        os: String(row.os || ''),
        kind: String(row.kind || ''),
        hostname: String(row.hostname || ''),
        provisionedBy: String(row.provisionedBy || ''),
        online: row.online,
        workspaceOk: row.workspaceOk,
        capabilities: row.capabilities || [],
        lastSeen: String(row.lastSeen || ''),
      })),
    }
  },

  'terminals.createLocal': async (_p, s) => {
    const row = await postJson('/api/runtime/devices?' + botQuery(s), { osHint: '' })
    const cmdsRaw = record(row.installCmds)
    const fallback = text(row.installCmd)
    const pick = (k: string) => text(cmdsRaw[k])
    const unix = pick('mac') || pick('linux') || pick('darwin') || pick('android') || fallback
    return {
      installCmd: fallback || unix,
      installCmds: {
        windows: pick('windows') || fallback,
        mac: pick('mac') || pick('darwin') || unix,
        linux: pick('linux') || unix,
        android: pick('android') || unix,
      },
    }
  },

  'terminals.createCloud': async (_p, s) => {
    const row = await postJson('/api/runtime/terminals?' + botQuery(s), { provisionedBy: 'platform', flavor: 'ubuntu' })
    const terminal = record(row.terminal)
    const deviceId = text(terminal.id)
    if (!deviceId) throw new HostRpcError('未返回云桌面', 'bad_response')
    return { deviceId }
  },

  'terminals.rename': async (p, s) => {
    const deviceId = requireText(p.deviceId, 'deviceId')
    const displayName = requireText(p.displayName, 'displayName')
    await parseApiResponse(
      await fetch('/api/runtime/terminals/' + encodeURIComponent(deviceId) + '?' + botQuery(s), {
        method: 'PATCH',
        credentials: 'include',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ displayName }),
      }),
    )
    return null
  },

  'terminals.unbind': async (p, s) => {
    const deviceId = requireText(p.deviceId, 'deviceId')
    await parseApiResponse(
      await fetch('/api/runtime/terminals/' + encodeURIComponent(deviceId) + '?' + botQuery(s), {
        method: 'DELETE',
        credentials: 'include',
      }),
    )
    return null
  },

  'terminals.openRemote': async (p) => {
    const deviceId = requireText(p.deviceId, 'deviceId')
    const label = text(p.label) || deviceId
    bridgeOpenRemote(deviceId, label)
    return null
  },

  'terminal.ensure': async (_p, s) => {
    const deviceId = deviceOf(s)
    const row = await postJson('/api/runtime/workspace', { deviceId })
    return {
      deviceId: text(row.deviceId) || deviceId,
      online: row.online !== false,
      message: text(row.message),
      kind: text(row.kind),
      protocol: text(row.protocol),
      os: text(row.os),
      capabilities: row.capabilities,
    }
  },

  'desktop.ensure': async (p, s) => {
    const deviceId = text(p.deviceId) || deviceOf(s)
    s.push('desktop.progress', { detail: '同步并安装虚拟桌面（首次可能需数分钟）…' })
    const row = await postJson('/api/runtime/desktop/ensure', {
      deviceId,
      force: p.force === true,
    })
    return {
      deviceId: text(row.deviceId) || deviceId,
      display: text(row.display),
      rc2: row.rc2 === true,
      owned: row.owned === true,
      message: text(row.message),
    }
  },

  'pty.open': async (p, s) => {
    const argv = Array.isArray(p.argv) ? p.argv.map((x) => String(x)) : []
    if (argv.length === 0) throw new HostRpcError('argv 不能为空', 'bad_params')
    const row = await postJson('/api/runtime/pty', {
      deviceId: deviceOf(s),
      argv,
      env: stringRecord(p.env),
      cwd: text(p.cwd) || undefined,
      cols: Number(p.cols) || 80,
      rows: Number(p.rows) || 24,
    })
    const ptyId = text(row.id)
    if (ptyId) s.relay.ownedPtys.add(ptyId)
    return { ptyId, online: row.online !== false, message: text(row.message) }
  },

  'pty.close': async (p, s) => {
    const ptyId = requireText(p.ptyId, 'ptyId')
    if (!s.relay.ownedPtys.has(ptyId)) throw new HostRpcError('ptyId 不属于本页面', 'forbidden')
    await parseApiResponse(await fetch('/api/runtime/pty/' + encodeURIComponent(ptyId), { method: 'DELETE', credentials: 'include' }))
    s.relay.ownedPtys.delete(ptyId)
    return null
  },

  'pty.attach': (p, s) => {
    const ptyId = requireText(p.ptyId, 'ptyId')
    if (!s.relay.ownedPtys.has(ptyId)) throw new HostRpcError('ptyId 不属于本页面', 'forbidden')
    s.relay.open(requireText(p.streamId, 'streamId'), '/ws/runtime/pty?id=' + encodeURIComponent(ptyId))
    return null
  },

  'rc.attach': (p, s) => {
    s.relay.open(requireText(p.streamId, 'streamId'), '/ws/rc?deviceId=' + encodeURIComponent(deviceOf(s)))
    return null
  },

  'rc.ice': async () => {
    const res = await fetch(apiUrl('/api/runtime/rc/ice'), { credentials: 'include', cache: 'no-store' })
    const body = await res.json().catch(() => undefined)
    return { status: res.status, body }
  },

  'stream.send': (p, s) => {
    s.relay.send(requireText(p.streamId, 'streamId'), p.data)
    return null
  },

  'stream.close': (p, s) => {
    s.relay.close(requireText(p.streamId, 'streamId'))
    return null
  },

  'platform.api': (p) =>
    runPluginApi({ method: text(p.method) || 'GET', path: requireText(p.path, 'path'), body: p.body, as: p.as === 'dataUrl' ? 'dataUrl' : 'json' }),

  'plugins.changed': async () => {
    await refreshPluginContributions(true)
    return null
  },
}
