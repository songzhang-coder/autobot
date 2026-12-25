/**
 * 插件贡献 Host：拉取已启用插件的贡献快照。
 */

import { parseApiResponse } from '@/shared/api'

/** 插件设置表单：schemaDoc 为 env.schema 只保留 settings.keys 的副本。 */
export type PluginSettingsContribution = {
  id: string
  plugin: string
  pluginId: string
  namespace: string
  title: string
  category: string
  order: number
  schemaDoc?: unknown
  description?: string
}

export type PluginCommandContribution = {
  id: string
  plugin: string
  pluginId: string
  description: string
  insertText: string
}

export type PluginWidgetContent = {
  /** V2 runtime action id resolved by the platform. */
  action?: string
  items?: string
  entry?: string
  value?: string
  label?: string
  refreshSec?: number
}

export type PluginSessionFieldContribution = {
  id: string
  plugin: string
  pluginId: string
  title: string
  /** 字段前置图标：插件声明的 Codicon 名（不含 codicon- 前缀）。 */
  icon: string
  /** 字段未选值时的提示文案，由插件声明。 */
  placeholder: string
  order: number
  envKey: string
  content: PluginWidgetContent
  /** 选中一项时执行的动作：input {value, item}，由动作的 envPatch 写会话环境。 */
  action: string
  /** 依赖的父 field id：父字段未选值时本字段只显示占位，父字段值变化时重拉选项。 */
  parent?: string
}

export type PluginViewContribution = {
  id: string
  plugin: string
  pluginId: string
  title: string
  order: number
  content: PluginWidgetContent
  /** 内核授予该插件的能力（workspace.read / process.pty / host.view / host.plugins 等）。 */
  grants?: string[]
  /** 契约字段（保留校验）；可见 env 变更经宿主 env.changed 推给已打开的插件页。 */
  watchEnvKeys?: string[]
  /** true：不出现在「+」页签目录，调用只转给绑定该 view 的悬浮面板。 */
  hidden?: boolean
  /** 页签图标（Codicon 名）。 */
  icon?: string
  /** 宿主入口：settings 已并入平台设置弹窗（遗留字段）；remote=终端菜单「远控」。 */
  hostEntry?: 'settings' | 'remote'
}

/** 输入框上方面板贡献（ui.json overlays，唯一槽位 form）。 */
export type PluginOverlayContribution = {
  id: string
  plugin: string
  pluginId: string
  title: string
  slot: 'form'
  order: number
  content: PluginWidgetContent
  /** 关联 views[].id：绑定该 view 的插件调用也推给这个面板。 */
  view?: string
  /** 内核授予该插件的能力（workspace.read / process.pty / host.view / host.plugins 等）。 */
  grants?: string[]
}

/** 事件订阅：内核按事件、order、插件名排好序。 */
export type PluginSubscription = {
  event: string
  plugin: string
  action: string
  /** 动作绑定的页签。 */
  view?: string
  title?: string
  order?: number
  when?: Record<string, string[]>
}

/** 插件登记 channel 插槽的贡献：动作列出当前插槽；view 是插件提供的设置页。 */
export type PluginChannelSlotsContribution = {
  plugin: string
  pluginId: string
  action: string
  view?: string
}

/** 插件登记唤醒插槽的贡献：动作列出当前插槽；view 是插件提供的设置页。 */
export type PluginWakeSlotsContribution = {
  plugin: string
  pluginId: string
  action: string
  view?: string
}

/** 插件登记模型插槽的贡献：动作列出当前插槽；view 是插件提供的设置页。 */
export type PluginLlmSlotsContribution = {
  plugin: string
  pluginId: string
  action: string
  view?: string
}

/** 插件登记工作环境插槽的贡献：动作列出当前插槽；view 是插件提供的设置页。 */
export type PluginWorkspaceSlotsContribution = {
  plugin: string
  pluginId: string
  action: string
  view?: string
}

export type PluginContributionsSnapshot = {
  settings: PluginSettingsContribution[]
  commands: PluginCommandContribution[]
  sessionFields: PluginSessionFieldContribution[]
  views: PluginViewContribution[]
  overlays: PluginOverlayContribution[]
  channelSlots: PluginChannelSlotsContribution[]
  wakeSlots: PluginWakeSlotsContribution[]
  llmSlots: PluginLlmSlotsContribution[]
  workspaceSlots: PluginWorkspaceSlotsContribution[]
  subscriptions: PluginSubscription[]
  /** 各插件可见的会话 env 键：平台保留键、自有键与声明读取的他人键。 */
  envVisible: Record<string, string[]>
  plugins: string[]
}

/** useSyncExternalStore 要求 getSnapshot 在无变更时返回同一引用。 */
const EMPTY_SNAPSHOT: PluginContributionsSnapshot = {
  settings: [],
  commands: [],
  sessionFields: [],
  views: [],
  overlays: [],
  channelSlots: [],
  wakeSlots: [],
  llmSlots: [],
  workspaceSlots: [],
  subscriptions: [],
  envVisible: {},
  plugins: [],
}

let cache: PluginContributionsSnapshot = EMPTY_SNAPSHOT
let loading: Promise<PluginContributionsSnapshot> | null = null
const listeners = new Set<() => void>()

export function getPluginContributionsSnapshot(): PluginContributionsSnapshot {
  return cache
}

/** 是否已成功拉过一次贡献（区别于初始空快照）。 */
export function pluginContributionsHydrated(): boolean {
  return cache !== EMPTY_SNAPSHOT
}

export function subscribePluginContributions(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

function emit(): void {
  for (const listener of listeners) listener()
}

/** 插件页可见的会话 env：只含该插件可见的键。 */
export function pluginVisibleSessionEnv(
  snap: PluginContributionsSnapshot,
  plugin: string,
  env: Record<string, string>,
): Record<string, string> {
  const out: Record<string, string> = {}
  for (const key of snap.envVisible[plugin] || []) {
    if (key in env) out[key] = String(env[key] ?? '')
  }
  return out
}

let terminal = ''
let botId = ''
let requestBot = ''
let requestTerminal = ''
const scopeListeners = new Set<() => void>()

/** 插件请求所属的助手和工作环境变化时通知（帮助面板等据此重拉）。 */
export function subscribePluginRequestScope(listener: () => void): () => void {
  scopeListeners.add(listener)
  return () => {
    scopeListeners.delete(listener)
  }
}

/** 当前插件请求的助手和工作环境，拼成稳定字符串供 useSyncExternalStore 比较。 */
export function pluginRequestScopeKey(): string {
  return `${contributionsBot()}\0${contributionsTerminal()}`
}

function emitScope(): void {
  for (const listener of scopeListeners) listener()
}

/** 插件贡献所属终端：主会话绑定的工作空间终端（WS_WORKSPACE_DEVICE）。 */
export function contributionsTerminal(): string {
  return requestTerminal || terminal
}

/** 当前插件请求所属助手：设置弹窗打开时用那一个助手，否则用当前助手。 */
export function contributionsBot(): string {
  return requestBot || botId
}

/** 主会话终端变化时调用：终端变了就按新终端重拉贡献。 */
export function setContributionsTerminal(next: string): void {
  const t = String(next || '').trim()
  if (t === terminal) return
  terminal = t
  emitScope()
  if (!t) return
  void refreshPluginContributions(true)
}

/** 当前助手变化时调用：页签目录按这个助手重建。 */
export function setContributionsBot(next: string): void {
  const id = String(next || '').trim()
  if (id === botId) return
  botId = id
  emitScope()
  if (terminal) void refreshPluginContributions(true)
}

/** 设置弹窗打开期间，插件接口改走这个助手和它的工作环境。关闭时传空，回到当前助手。 */
export function setPluginRequestScope(bot: string, term: string): void {
  const before = pluginRequestScopeKey()
  requestBot = String(bot || '').trim()
  requestTerminal = String(term || '').trim()
  if (pluginRequestScopeKey() !== before) emitScope()
}

/** 插件接口地址带上 terminal 和助手。
 * 传入 botOverride 时用这一次调用的助手，关掉设置弹窗清掉页面上的助手编号后仍然写回原来那个。
 */
export function withTerminal(path: string, terminalId?: string, botOverride?: string): string {
  const [pathname, query = ''] = path.split('?', 2)
  const params = new URLSearchParams(query)
  params.set('terminal', String(terminalId || '').trim() || requestTerminal || terminal)
  const bot = botOverride !== undefined ? String(botOverride).trim() : requestBot || botId
  if (bot) params.set('bot', bot)
  else params.delete('bot')
  return `${pathname}?${params.toString()}`
}

/** 贡献载荷所属终端（服务端写在 terminal.id）。 */
function bodyTerminal(body: Record<string, unknown>): string {
  const t = body.terminal
  return t && typeof t === 'object' ? String((t as Record<string, unknown>).id || '').trim() : ''
}

function bodyBot(body: Record<string, unknown>): string {
  return String(body.botId || '').trim()
}

function contributionsFromBody(raw: Record<string, unknown>): PluginContributionsSnapshot {
  const settings = Array.isArray(raw.settings)
    ? (raw.settings as PluginSettingsContribution[])
    : []
  const commands = Array.isArray(raw.commands)
    ? (raw.commands as PluginCommandContribution[])
    : []
  const envVisible: Record<string, string[]> = {}
  if (raw.envVisible && typeof raw.envVisible === 'object') {
    for (const [plugin, keys] of Object.entries(raw.envVisible as Record<string, unknown>)) {
      envVisible[plugin] = Array.isArray(keys) ? keys.map(String) : []
    }
  }
  const sessionFields = Array.isArray(raw.sessionFields)
    ? (raw.sessionFields as PluginSessionFieldContribution[])
    : []
  const views = Array.isArray(raw.views)
    ? (raw.views as PluginViewContribution[])
    : []
  const overlays = Array.isArray(raw.overlays)
    ? (raw.overlays as PluginOverlayContribution[])
    : []
  const channelSlots = Array.isArray(raw.channelSlots)
    ? (raw.channelSlots as PluginChannelSlotsContribution[])
    : []
  const wakeSlots = Array.isArray(raw.wakeSlots)
    ? (raw.wakeSlots as PluginWakeSlotsContribution[])
    : []
  const llmSlots = Array.isArray(raw.llmSlots)
    ? (raw.llmSlots as PluginLlmSlotsContribution[])
    : []
  const workspaceSlots = Array.isArray(raw.workspaceSlots)
    ? (raw.workspaceSlots as PluginWorkspaceSlotsContribution[])
    : []
  const subscriptions = Array.isArray(raw.subscriptions)
    ? (raw.subscriptions as PluginSubscription[])
    : []
  const plugins = Array.isArray(raw.plugins) ? raw.plugins.map(String) : []
  return {
    settings,
    commands,
    sessionFields,
    views,
    overlays,
    channelSlots,
    wakeSlots,
    llmSlots,
    workspaceSlots,
    subscriptions,
    envVisible,
    plugins,
  }
}

/** 把 contributions 载荷写入本地缓存并通知订阅方；载荷所属终端、助手与当前一致时生效。 */
export function applyPluginContributionsBody(body: Record<string, unknown> | null | undefined): PluginContributionsSnapshot {
  const raw = body && typeof body === 'object' ? body : {}
  if (bodyTerminal(raw) !== terminal) return cache
  const gotBot = bodyBot(raw)
  if (botId && gotBot && gotBot !== botId) return cache
  cache = contributionsFromBody(raw)
  emit()
  return cache
}

/** 读取指定助手在指定终端上的贡献，不改当前页签缓存。 */
export async function fetchPluginContributions(bot: string, term: string): Promise<PluginContributionsSnapshot> {
  const params = new URLSearchParams()
  if (term) params.set('terminal', term)
  if (bot) params.set('bot', bot)
  const body = await parseApiResponse<Record<string, unknown>>(
    await fetch(`/api/plugins/contributions?${params.toString()}`, { cache: 'no-store' }),
  )
  return contributionsFromBody(body && typeof body === 'object' ? body : {})
}

/**
 * 刷新已启用插件贡献；启停插件后调用。
 *
 * `onError` 供界面把失败原因转成中文提示（见 `pluginContributionsFailureText`）；
 * 不传时保持原行为，只写控制台，避免后台刷新弹出无意义 toast。
 */
export async function refreshPluginContributions(
  force = false,
  onError?: (err: unknown) => void,
): Promise<PluginContributionsSnapshot> {
  if (!force && loading) return loading
  loading = (async () => {
    try {
      const body = await parseApiResponse<Record<string, unknown>>(
        await fetch(withTerminal('/api/plugins/contributions'), { cache: 'no-store' }),
      )
      return applyPluginContributionsBody(body)
    } catch (err) {
      if (onError) onError(err)
      else console.warn('加载插件贡献失败', err)
      return cache
    } finally {
      loading = null
    }
  })()
  return loading
}
