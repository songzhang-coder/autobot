/**
 * 原插件页 plugin-sdk 的平台替身：toast / 贡献刷新 / 动作 / 终端管理。
 */
import { notify, type NotifyLevel } from '@/shared/ui'
import { parseApiResponse } from '@/shared/api'
import {
  contributionsTerminal,
  refreshPluginContributions,
  withTerminal,
} from '@/features/plugins/contributionHost'
import { runPluginAction as runHostPluginAction } from '@/features/plugin-host/pluginFetch'
import {
  ensureDesktopRemote,
  fetchHostTerminals,
} from '@/features/plugin-host/hostTerminalsApi'
import { bridgeOpenRemote } from '@/features/plugin-host/workspaceHostBridge'
import { httpOriginForApi } from '@/shared/api'

export type HostContext = {
  plugin?: string
  view?: string
  sessionId?: string
  env?: Record<string, string>
  visible?: boolean
}

type ContextListener = (ctx: HostContext) => void

const contextListeners = new Set<ContextListener>()
let lastCtx: HostContext = {
  plugin: '',
  env: {},
  visible: true,
}

/** Host 在会话/终端变化时推送；打开设置弹窗时也会推一次。 */
export function pushHostContext(patch: Partial<HostContext>): void {
  lastCtx = { ...lastCtx, ...patch, env: { ...(lastCtx.env || {}), ...(patch.env || {}) } }
  for (const fn of contextListeners) fn(lastCtx)
}

export function onContext(fn: ContextListener): () => void {
  contextListeners.add(fn)
  fn(lastCtx)
  return () => {
    contextListeners.delete(fn)
  }
}

export function toast(message: string, level: NotifyLevel | 'info' = 'info'): void {
  notify.push(message, level === 'info' ? 'info' : level)
}

export function pluginsChanged(): void {
  void refreshPluginContributions(true)
}

/** 会话事件总线占位（原 emit）；平台侧刷新贡献即可。 */
export function emit(_event: string, _payload?: unknown): void {
  pluginsChanged()
}

export function host() {
  return {
    context: () => lastCtx,
  }
}

/** 图标等同源 fetch 转 data URL。 */
export async function apiDataUrl(path: string): Promise<string> {
  const url = path.startsWith('http') ? path : new URL(withTerminal(path), httpOriginForApi() + '/').toString()
  const res = await fetch(url, { credentials: 'include', cache: 'no-store' })
  if (!res.ok) throw new Error(`图标 ${res.status}`)
  const blob = await res.blob()
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error || new Error('读取失败'))
    reader.readAsDataURL(blob)
  })
}

export async function runAction(
  action: string,
  input?: Record<string, unknown>,
  plugin?: string,
  scope?: { botId?: string; terminal?: string },
): Promise<Record<string, unknown>> {
  const name = String(plugin || '').trim()
  if (!name) throw new Error('缺少 plugin')
  const body = await runHostPluginAction({
    plugin: name,
    action,
    input,
    botId: scope?.botId,
    terminal: scope?.terminal,
  })
  return body && typeof body === 'object' ? (body as Record<string, unknown>) : {}
}

async function postJson(path: string, body: unknown): Promise<Record<string, unknown>> {
  return parseApiResponse<Record<string, unknown>>(
    await fetch(path, {
      method: 'POST',
      credentials: 'include',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(body ?? {}),
    }),
  )
}

function withBot(path: string, botId: string): string {
  const bot = String(botId || '').trim()
  if (!bot) throw new Error('bot 必填')
  const join = path.includes('?') ? '&' : '?'
  return path + join + 'bot=' + encodeURIComponent(bot)
}

export async function listTerminals(botId: string): Promise<{
  terminals: Array<Record<string, unknown>>
  seeding: boolean
  current: string
}> {
  const { terminals, seeding } = await fetchHostTerminals(botId)
  return {
    current: String((lastCtx.env || {}).WS_WORKSPACE_DEVICE || ''),
    seeding,
    terminals: terminals.map((row) => ({
      id: row.id,
      label: row.label || row.displayName || row.id,
      displayName: row.displayName || row.label || row.id,
      os: String(row.os || ''),
      kind: String(row.kind || ''),
      hostname: String(row.hostname || ''),
      provisionedBy: String(row.provisionedBy || ''),
      platformFlavor: String(row.platformFlavor || ''),
      online: row.online,
      workspaceOk: row.workspaceOk,
      capabilities: row.capabilities || [],
      lastSeen: String(row.lastSeen || ''),
      version: String(row.version || ''),
      latestVersion: String(row.latestVersion || ''),
      updateAvailable: row.updateAvailable === true,
    })),
  }
}

type LocalInstallCmds = {
  installCmd: string
  installCmds: { windows: string; mac: string; linux: string; android: string }
}

async function createLocalDevice(path: string): Promise<LocalInstallCmds> {
  const row = await postJson(path, { osHint: '' })
  const cmdsRaw = (row.installCmds && typeof row.installCmds === 'object'
    ? row.installCmds
    : {}) as Record<string, unknown>
  const fallback = String(row.installCmd || '')
  const pick = (k: string) => String(cmdsRaw[k] || '')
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
}

export async function createLocalTerminal(botId: string): Promise<LocalInstallCmds> {
  return createLocalDevice(withBot('/api/runtime/devices', botId))
}

/** 账号级旧入口：首次新建助手前还没有助手可归属时签发本机安装票。 */
export async function createAccountLocalTerminal(): Promise<LocalInstallCmds> {
  return createLocalDevice('/api/runtime/devices')
}

async function createCloudDevice(path: string, flavor: 'ubuntu'): Promise<{ deviceId: string }> {
  const row = await postJson(path, { provisionedBy: 'platform', flavor })
  const terminal = (row.terminal && typeof row.terminal === 'object' ? row.terminal : {}) as Record<
    string,
    unknown
  >
  const deviceId = String(terminal.id || '').trim()
  if (!deviceId) throw new Error('未返回云桌面')
  return { deviceId }
}

export async function createCloudTerminal(
  botId: string,
  flavor: 'ubuntu' = 'ubuntu',
): Promise<{ deviceId: string }> {
  return createCloudDevice(withBot('/api/runtime/terminals', botId), flavor)
}

/** 账号级旧入口：首次新建助手前还没有助手可归属时新建云桌面。 */
export async function createAccountCloudTerminal(
  flavor: 'ubuntu' = 'ubuntu',
): Promise<{ deviceId: string }> {
  return createCloudDevice('/api/runtime/terminals', flavor)
}

export async function renameTerminal(botId: string, deviceId: string, displayName: string): Promise<void> {
  await parseApiResponse(
    await fetch(withBot('/api/runtime/terminals/' + encodeURIComponent(deviceId), botId), {
      method: 'PATCH',
      credentials: 'include',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ displayName }),
    }),
  )
}

export async function unbindTerminal(botId: string, deviceId: string): Promise<void> {
  await parseApiResponse(
    await fetch(withBot('/api/runtime/terminals/' + encodeURIComponent(deviceId), botId), {
      method: 'DELETE',
      credentials: 'include',
    }),
  )
}

export async function updateTerminalRuntime(botId: string, deviceId: string): Promise<void> {
  await postJson(withBot('/api/runtime/terminals/' + encodeURIComponent(deviceId) + '/update', botId), {})
}

export async function openRemoteTerminal(deviceId: string, label: string): Promise<void> {
  bridgeOpenRemote(deviceId, label || deviceId)
}

export async function ensureDesktop(
  deviceId: string,
  opts?: { force?: boolean },
): Promise<{
  deviceId: string
  display: string
  rc2: boolean
  owned: boolean
  message: string
}> {
  return ensureDesktopRemote(deviceId, opts)
}

void contributionsTerminal
