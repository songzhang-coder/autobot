/**
 * 插件中心 API：商店 / 已装 / 设置 / MR / 本地 git 均走平台接口。
 */
import { httpOriginForApi, parseApiList, parseApiResponse } from '@/shared/api'
import { withTerminal } from '@/features/plugins/contributionHost'

export type PluginRow = {
  id: string
  name: string
  displayName: string
  description: string
  iconUrl: string
  installed: boolean
  version: string
  projectId: number
  dirty: boolean
  ahead: number
  updateAvailable: boolean
  unavailable: string
}

type Me = { username: string; gitlabUrl: string; group: string; dir: string }

export type SettingsContribution = {
  plugin: string
  namespace: string
  title: string
  order: number
  schemaDoc?: SchemaDoc
}

export type SchemaProp = {
  type?: string
  title?: string
  description?: string
  default?: unknown
  enum?: string[]
  required?: string[]
  items?: SchemaProp
  properties?: Record<string, SchemaProp>
  'x-collection'?: string
  'x-itemId'?: string
  'x-itemLabel'?: string
  'x-hidden'?: boolean
  'x-secret'?: boolean
  'x-readonly'?: boolean
  'x-order'?: number
  'x-widget'?: string
  'x-ok-prefix'?: string
  'x-load-action'?: string
  'x-poll-action'?: string
  /** 依赖同表单其它字段：{ field: value | value[] }，全部匹配才显示。 */
  'x-when'?: Record<string, string | string[]>
  /** enum 选项展示文案：值 → 标题。 */
  'x-enumLabels'?: Record<string, string>
  'x-action'?: FieldAction
  'x-actions'?: FieldAction[]
}

export type FieldAction = {
  id: string
  label?: string
  confirm?: string
  whenNotPrefix?: string
  whenPrefix?: string
}

export type SchemaDoc = {
  title?: string
  description?: string
  required?: string[]
  properties?: Record<string, SchemaProp>
  'x-scalarTitle'?: string
  'x-scalarDescription'?: string
}

/** 一次插件请求所属的助手。设置弹窗把打开时的助手传进来，读写落在这个助手上。 */
export type BotScope = { botId: string; terminal?: string }

function apiUrl(path: string, scope?: BotScope): string {
  return new URL(
    withTerminal(path, scope?.terminal, scope ? scope.botId : undefined),
    httpOriginForApi() + '/',
  ).toString()
}

async function request<T>(path: string, init?: { method?: string; body?: unknown; scope?: BotScope }): Promise<T> {
  const method = init?.method || 'GET'
  const opts: RequestInit = { method, credentials: 'include', cache: 'no-store' }
  if (init?.body !== undefined) {
    opts.headers = { 'Content-Type': 'application/json' }
    opts.body = JSON.stringify(init.body)
  }
  return parseApiResponse<T>(await fetch(apiUrl(path, init?.scope), opts))
}

let meCache: Promise<Me> | null = null
export function fetchMe(): Promise<Me> {
  if (!meCache) {
    meCache = request<Me>('/api/plugins/me').catch((err) => {
      meCache = null
      throw err
    })
  }
  return meCache
}

type InstalledItem = {
  name: string
  displayName?: string
  description?: string
  version?: string
  iconUrl?: string
  updateAvailable?: boolean
  error?: string
}

export type TerminalCall = {
  terminal: string
  event: string
  action: string
  status: 'running' | 'done' | 'error'
  startedAt: string
  finishedAt?: string
  result?: unknown
  error?: string
}

export async function fetchTerminalCalls(plugin: string, scope?: BotScope): Promise<TerminalCall[]> {
  const items = await request<TerminalCall[]>(
    `/api/plugins/${encodeURIComponent(plugin)}/terminal-calls`,
    { scope },
  )
  return Array.isArray(items) ? items : []
}

type GitItem = { name: string; dirty: boolean; ahead: number }

async function fetchInstalled(scope?: BotScope): Promise<InstalledItem[]> {
  const { items } = await parseApiList<InstalledItem>(
    await fetch(apiUrl('/api/plugins/installed', scope), { credentials: 'include', cache: 'no-store' }),
  )
  return items
}

const localInFlight = new Map<string, Promise<PluginRow[]>>()
let remoteChanged = false

export function markRemoteChanged(): void {
  remoteChanged = true
}

export function fetchLocalQuick(): Promise<PluginRow[]> {
  return loadLocal(null)
}

export function fetchLocal(scope?: BotScope): Promise<PluginRow[]> {
  const key = `${scope?.botId || ''}\0${scope?.terminal || ''}`
  const existing = localInFlight.get(key)
  if (existing) return existing
  const fetchMode = remoteChanged ? '1' : undefined
  remoteChanged = false
  const promise = loadLocal(fetchMode, scope).finally(() => {
    localInFlight.delete(key)
  })
  localInFlight.set(key, promise)
  return promise
}

/** 把已装插件收成列表行；工作区 git 状态稍后由 applyLocalGit 补上。 */
function installedRow(item: InstalledItem): PluginRow {
  return {
    id: item.name,
    name: item.name,
    displayName: item.displayName || item.name,
    description: item.description || '',
    iconUrl: item.iconUrl || '',
    installed: true,
    version: item.version || '',
    projectId: 0,
    dirty: false,
    ahead: 0,
    updateAvailable: !!item.updateAvailable,
    unavailable: item.error || '',
  }
}

/** 本地列表先出已装插件卡片，不等工作区 git 状态。 */
export async function fetchInstalledRows(scope?: BotScope): Promise<PluginRow[]> {
  const items = await fetchInstalled(scope)
  return items.map(installedRow)
}

async function fetchLocalGitWithMode(fetchMode: string, scope?: BotScope): Promise<GitItem[]> {
  try {
    const { items } = await parseApiList<GitItem>(
      await fetch(apiUrl(`/api/plugins/local?fetch=${encodeURIComponent(fetchMode)}`, scope), {
        credentials: 'include',
        cache: 'no-store',
      }),
    )
    return items
  } catch {
    return []
  }
}

/** 工作区各插件克隆的 dirty / ahead；打开列表时不 fetch 远端。 */
export async function fetchLocalGit(scope?: BotScope): Promise<GitItem[]> {
  return fetchLocalGitWithMode('0', scope)
}

/** 把 git 状态写回已装列表行，供「已修改 / 待合并」徽标和提交按钮使用。 */
export function applyLocalGit(rows: PluginRow[], git: GitItem[]): PluginRow[] {
  const status = new Map(git.map((g) => [g.name, g]))
  return rows.map((row) => ({
    ...row,
    dirty: !!status.get(row.name)?.dirty,
    ahead: status.get(row.name)?.ahead || 0,
  }))
}

async function loadLocal(fetchMode: string | undefined | null, scope?: BotScope): Promise<PluginRow[]> {
  const rows = await fetchInstalledRows(scope)
  if (fetchMode === null) return rows
  const git = await fetchLocalGitWithMode(fetchMode || '0', scope)
  return applyLocalGit(rows, git)
}

type StoreItem = {
  name: string
  displayName: string
  description: string
  version: string
  projectId: number
  installed: boolean
  iconUrl?: string
  error?: string
}

export type Page<T> = { items: T[]; nextPage: number; total: number; totalPages: number }

const STORE_PAGE_SIZE = 20

export async function fetchStorePage(query: string, page: number, scope?: BotScope): Promise<Page<PluginRow>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(STORE_PAGE_SIZE) })
  if (query.trim()) params.set('query', query.trim())
  const res = await fetch(apiUrl(`/api/plugins/store?${params}`, scope), {
    credentials: 'include',
    cache: 'no-store',
  })
  const { items, total, page: pageNo, pageSize } = await parseApiList<StoreItem>(res)
  const totalCount = Number(total) || 0
  const size = Number(pageSize) || STORE_PAGE_SIZE
  const totalPages = Math.ceil(totalCount / size)
  const p = Number(pageNo) || page
  return {
    items: items.map((row) => ({
      id: row.name,
      name: row.name,
      displayName: row.displayName || row.name,
      description: row.description || '',
      iconUrl: row.iconUrl || '',
      installed: !!row.installed,
      version: row.version || '',
      projectId: row.projectId,
      dirty: false,
      ahead: 0,
      updateAvailable: false,
      unavailable: row.error || '',
    })),
    nextPage: p < totalPages ? p + 1 : 0,
    total: totalCount,
    totalPages,
  }
}

export async function installPlugin(name: string, scope?: BotScope): Promise<InstalledItem> {
  return request<InstalledItem>(`/api/plugins/${encodeURIComponent(name)}/install`, {
    method: 'POST',
    scope,
  })
}

export async function updatePlugin(name: string, scope?: BotScope): Promise<InstalledItem> {
  return request<InstalledItem>(`/api/plugins/${encodeURIComponent(name)}/update`, {
    method: 'POST',
    scope,
  })
}

export async function uninstallPlugin(name: string, scope?: BotScope): Promise<void> {
  await request<unknown>(`/api/plugins/${encodeURIComponent(name)}`, {
    method: 'DELETE',
    scope,
  })
}

export async function submitMergeRequest(name: string, title: string, scope?: BotScope): Promise<string> {
  const out = await request<string>(`/api/plugins/${encodeURIComponent(name)}/merge-request`, {
    method: 'POST',
    body: { title },
    scope,
  })
  return typeof out === 'string' ? out : String(out || '')
}

export async function archivePlugin(projectId: number): Promise<void> {
  await request('/api/plugins/archive', { method: 'POST', body: { projectId } })
}

export async function fetchIsMaintainer(): Promise<boolean> {
  try {
    return !!(await request<boolean>('/api/plugins/is-maintainer'))
  } catch {
    return false
  }
}

export type MergeRequestItem = {
  iid: number
  project_id: number
  title: string
  description: string
  web_url: string
  created_at: string
  merge_status: string
  has_conflicts: boolean
  author: { username: string; name: string }
  references: { full: string }
}

type RawPage<T> = {
  items?: T[]
  nextPage?: number
  total?: number
  totalPages?: number
  page?: number
}

function toPage<T, R>(out: RawPage<T> | undefined, map: (item: T) => R): Page<R> {
  return {
    items: (Array.isArray(out?.items) ? out.items : []).map(map),
    nextPage: Number(out?.nextPage) || 0,
    total: Number(out?.total) || 0,
    totalPages: Number(out?.totalPages) || 0,
  }
}

export async function fetchMergeRequestPage(query: string, page: number): Promise<Page<MergeRequestItem>> {
  const params = new URLSearchParams({ page: String(page) })
  if (query.trim()) params.set('query', query.trim())
  const out = await request<RawPage<MergeRequestItem>>(`/api/plugins/merge-requests?${params}`)
  return toPage(out, (item) => item)
}

export async function mergeMergeRequest(item: MergeRequestItem): Promise<void> {
  await request('/api/plugins/merge-requests/merge', {
    method: 'POST',
    body: { projectId: item.project_id, iid: item.iid },
  })
}

export async function closeMergeRequest(item: MergeRequestItem): Promise<void> {
  await request('/api/plugins/merge-requests/close', {
    method: 'POST',
    body: { projectId: item.project_id, iid: item.iid },
  })
}

export async function fetchSettingsContributions(scope?: BotScope): Promise<SettingsContribution[]> {
  const data = await request<{ settings?: SettingsContribution[] }>('/api/plugins/contributions', { scope })
  const list = Array.isArray(data?.settings) ? data.settings : []
  return [...list].sort((a, b) => (a.order || 0) - (b.order || 0))
}

export type BotOption = { id: string; title: string }

export async function fetchBots(): Promise<BotOption[]> {
  const items = await request<BotOption[]>('/api/bots')
  return Array.isArray(items) ? items : []
}

function envPath(plugin: string): string {
  return `/api/user/env/${encodeURIComponent(plugin)}`
}

export async function readEnv(plugin: string, scope: BotScope): Promise<Record<string, unknown>> {
  const data = await request<{ env?: Record<string, unknown> }>(envPath(plugin), { scope })
  return data?.env && typeof data.env === 'object' ? data.env : {}
}

export async function patchEnv(plugin: string, patch: Record<string, unknown>, scope: BotScope): Promise<void> {
  await request(envPath(plugin), { method: 'PUT', body: { env: patch }, scope })
}
