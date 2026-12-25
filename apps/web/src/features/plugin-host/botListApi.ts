/**
 * 助手 REST：一人多条，每条绑定一条活着的会话。岗位职责写入 PROMPT_SESSION_RULES；PROMPT_BASELINE 由后端写入。
 * 主 bot 模型写入 LLM_PROVIDER_ID；长任务模型池写入 LLM_SUBTASK_PROVIDER_ID（多选轮询）。
 * 模型插槽绑定：主模型 llmSlot 与长任务模型池 subtaskLlmSlots 存 `plugin/slotId`，由插件 syncModel 展开。
 *
 *   GET    /api/bots
 *   POST   /api/bots  body { title?, duty?, avatarUrl?, modelProviderId?, subtaskModelProviderIds? }
 *   GET    /api/bots/{id}
 *   PATCH  /api/bots/{id}  body { title?, duty?, status?, nextWakeAt?, wakeText?, avatarUrl?, modelProviderId?, subtaskModelProviderIds? }
 *   POST   /api/bots/{id}/workspace/migrate  body { workspaceDevice, workspaceDeviceLabel? }
 *   DELETE /api/bots/{id}
 */

import { httpOriginForApi, parseApiList, parseApiResponse } from '@/shared/api'
import { normalizeTasks, normalizeWakeBlocks, normalizeWakeCron } from './botListFormat'

export {
  formatBotTaskState,
  formatBotWakeParts,
  formatDurationMs,
  formatWakeAt,
  orderLongTasks,
  wakeBlockLabel,
  wakeBlocksOf,
  wakeCronOf,
  wakeRingPercentage,
} from './botListFormat'

export type BotTask = {
  sessionId: string
  title: string
  status?: string
  createdAt?: string
  updatedAt?: string
  /** 开始时间（与 createdAt 同口径）。 */
  startedAt?: string
  /** 结束时间；进行中为空。 */
  endedAt?: string
  /** 耗时毫秒：落盘 activeDurationMs。 */
  durationMs?: number
  /** 落盘累计 token。 */
  totalTokens?: number
  /** 文件变更新增行。 */
  additions?: number
  /** 文件变更删除行。 */
  deletions?: number
  /** 改动过的文件数。 */
  changedFiles?: number
  running?: boolean
}

export type BotListItem = {
  id: string
  userId?: string
  title: string
  sessionId?: string
  duty?: string
  modelProviderId?: string
  /** 长任务模型池；新建长任务按顺序轮询。 */
  subtaskModelProviderIds?: string[]
  /** 绑定的主模型插槽：全局 id `plugin/slotId`。 */
  llmSlot?: string
  /** 绑定的长任务模型池：全局 id `plugin/slotId` 数组，按顺序轮询。 */
  subtaskLlmSlots?: string[]
  status?: string
  nextWakeAt?: string
  wakeText?: string
  /** 分块唤醒词：assistant / 插件通道名 / task:<id> → 正文。 */
  wakeBlocks?: Record<string, string>
  /** 站立 cron 唤醒（开轮保留）。 */
  wakeCron?: BotWakeCronEntry[]
  avatarUrl?: string
  workspaceDevice?: string
  workspaceDeviceLabel?: string
  /** 绑定的 channel 插槽：全局 id `plugin/slotId`。 */
  channelSlots?: string[]
  /** 绑定的唤醒插槽：全局 id `plugin/slotId`。 */
  wakeSlots?: string[]
  /** 快速模式：本尊主会话走 Realtime 文本追加；默认 false。 */
  fastMode?: boolean
  /** 服务端：岗位工作环境迁移进行中 */
  migrating?: boolean
  createdAt?: string
  updatedAt?: string
  tasks?: BotTask[]
}

export type BotWakeBlock = { key: string; label: string; text: string }

export type BotWakeCronEntry = {
  id: string
  expr: string
  tz?: string
  text?: string
}

export type BotWakeParts = {
  when: string
  text: string
  blocks: BotWakeBlock[]
  cron: BotWakeCronEntry[]
}

export type BotPatch = {
  title?: string
  duty?: string
  status?: string
  nextWakeAt?: string
  wakeText?: string
  wakeCron?: BotWakeCronEntry[]
  avatarUrl?: string
  modelProviderId?: string
  subtaskModelProviderIds?: string[]
  llmSlot?: string
  subtaskLlmSlots?: string[]
  channelSlots?: string[]
  wakeSlots?: string[]
  fastMode?: boolean
}

function apiUrl(path: string): string {
  return new URL(path, httpOriginForApi() + '/').toString()
}

export function botIdOf(item: BotListItem): string {
  return String(item?.id ?? '').trim()
}

export function botSessionIdOf(item: BotListItem): string {
  return String(item?.sessionId ?? '').trim()
}

/** 会话所属助手：本尊 sessionId，或长任务 sessionId。 */
export function botIdForSession(
  bots: readonly BotListItem[] | null | undefined,
  sessionId: string,
): string {
  const sid = String(sessionId || '').trim()
  if (!sid || !bots?.length) return ''
  for (const row of bots) {
    if (botSessionIdOf(row) === sid) return botIdOf(row)
  }
  for (const row of bots) {
    if (botTasksOf(row).some((task) => task.sessionId === sid)) return botIdOf(row)
  }
  return ''
}

export function botListTitle(item: BotListItem): string {
  const title = String(item?.title ?? '').trim()
  return title || '助手'
}

export function botDutyOf(item: BotListItem): string {
  return String(item?.duty ?? '')
}

export function botAvatarOf(item: BotListItem): string {
  return String(item?.avatarUrl ?? '').trim()
}

export function botModelProviderIdOf(item: BotListItem): string {
  return String(item?.modelProviderId ?? '').trim()
}


export function botLlmSlotOf(item: BotListItem): string {
  return String(item?.llmSlot ?? '').trim()
}

export function botSubtaskLlmSlotsOf(item: BotListItem): string[] {
  const raw = item?.subtaskLlmSlots
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  const seen = new Set<string>()
  for (const row of raw) {
    const id = String(row ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

export function botSubtaskModelProviderIdsOf(item: BotListItem): string[] {
  const raw = item?.subtaskModelProviderIds
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  const seen = new Set<string>()
  for (const row of raw) {
    const id = String(row ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

export function botWorkspaceDeviceOf(item: BotListItem): string {
  return String(item?.workspaceDevice ?? '').trim()
}

export function botWorkspaceDeviceLabelOf(item: BotListItem): string {
  return String(item?.workspaceDeviceLabel ?? '').trim()
}

export function botChannelSlotsOf(item: BotListItem): string[] {
  const raw = item?.channelSlots
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  const seen = new Set<string>()
  for (const row of raw) {
    const id = String(row ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

export function botWakeSlotsOf(item: BotListItem): string[] {
  const raw = item?.wakeSlots
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  const seen = new Set<string>()
  for (const row of raw) {
    const id = String(row ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

export function botStatusOf(item: BotListItem): string {
  return String(item?.status ?? '').trim() || 'running'
}

export function botPaused(item: BotListItem): boolean {
  return botStatusOf(item) === 'paused'
}

export function botTasksOf(item: BotListItem | null | undefined): BotTask[] {
  return normalizeTasks(item?.tasks)
}

function normalizeBot(body: BotListItem, fallbackId = ''): BotListItem {
  return {
    ...body,
    id: botIdOf(body) || fallbackId,
    title: botListTitle(body),
    sessionId: botSessionIdOf(body),
    duty: botDutyOf(body),
    modelProviderId: botModelProviderIdOf(body),
    subtaskModelProviderIds: botSubtaskModelProviderIdsOf(body),
    llmSlot: botLlmSlotOf(body),
    subtaskLlmSlots: botSubtaskLlmSlotsOf(body),
    workspaceDevice: botWorkspaceDeviceOf(body),
    workspaceDeviceLabel: botWorkspaceDeviceLabelOf(body),
    channelSlots: botChannelSlotsOf(body),
    wakeSlots: botWakeSlotsOf(body),
    fastMode: Boolean(body?.fastMode),
    status: botStatusOf(body),
    migrating: !!body?.migrating,
    nextWakeAt: String(body?.nextWakeAt ?? '').trim(),
    wakeText: String(body?.wakeText ?? '').trim(),
    wakeBlocks: normalizeWakeBlocks(body?.wakeBlocks, String(body?.wakeText ?? '').trim()),
    wakeCron: normalizeWakeCron(body?.wakeCron),
    avatarUrl: botAvatarOf(body),
    tasks: normalizeTasks(body?.tasks),
  }
}

export type BotWorkspaceMigrateResult = {
  workspaceDevice: string
  workspaceDeviceLabel: string
  filesCopied: number
  sessionIds: string[]
}

/** 把助手岗位沙箱与 MEMORY 迁到目标工作环境，并改本尊与名下会话绑定。 */
export async function migrateBotWorkspace(
  id: string,
  workspaceDevice: string,
  workspaceDeviceLabel?: string,
): Promise<BotWorkspaceMigrateResult> {
  const botId = String(id || '').trim()
  const device = String(workspaceDevice || '').trim()
  if (!botId) throw new Error('botId 为空')
  if (!device) throw new Error('workspaceDevice 为空')
  const label = String(workspaceDeviceLabel || '').trim()
  const res = await fetch(
    apiUrl('/api/bots/' + encodeURIComponent(botId) + '/workspace/migrate'),
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'include',
      body: JSON.stringify({
        workspaceDevice: device,
        workspaceDeviceLabel: label,
      }),
    },
  )
  const body = await parseApiResponse<{
    workspaceDevice?: string
    workspaceDeviceLabel?: string
    filesCopied?: number
    sessionIds?: string[]
  }>(res)
  return {
    workspaceDevice: String(body?.workspaceDevice || device).trim() || device,
    workspaceDeviceLabel: String(body?.workspaceDeviceLabel || label || device).trim() || device,
    filesCopied: Number(body?.filesCopied || 0),
    sessionIds: Array.isArray(body?.sessionIds)
      ? body.sessionIds.map((sid) => String(sid || '').trim()).filter(Boolean)
      : [],
  }
}

export async function fetchBotList(): Promise<BotListItem[]> {
  const { items } = await parseApiList<BotListItem>(
    await fetch(apiUrl('/api/bots'), { credentials: 'include' }),
  )
  return items.map((item) => normalizeBot(item))
}

export async function fetchBot(id: string): Promise<BotListItem> {
  const botId = String(id || '').trim()
  if (!botId) throw new Error('botId 为空')
  const res = await fetch(apiUrl('/api/bots/' + encodeURIComponent(botId)), {
    credentials: 'include',
  })
  const body = await parseApiResponse<BotListItem>(res)
  const got = botIdOf(body)
  if (!got) throw new Error('未返回助手 id')
  return normalizeBot(body, got)
}

export async function createBot(
  patch: {
    title?: string
    duty?: string
    avatarUrl?: string
    modelProviderId?: string
    subtaskModelProviderIds?: string[]
    llmSlot?: string
    subtaskLlmSlots?: string[]
    workspaceDevice?: string
    workspaceDeviceLabel?: string
    provisionWorkspace?: string
    channelSlots?: string[]
    wakeSlots?: string[]
  },
): Promise<BotListItem> {
  const device = String(patch.workspaceDevice || '').trim()
  const provision = String(patch.provisionWorkspace || '').trim()
  if (!device && !provision) throw new Error('请为这个助手准备一台云桌面')
  const label = device ? String(patch.workspaceDeviceLabel || '').trim() || device : '' 
  const res = await fetch(apiUrl('/api/bots'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    credentials: 'include',
    body: JSON.stringify({
      title: String(patch.title || '').trim(),
      duty: String(patch.duty || '').trim(),
      avatarUrl: String(patch.avatarUrl || '').trim(),
      modelProviderId: String(patch.modelProviderId || '').trim(),
      subtaskModelProviderIds: botSubtaskModelProviderIdsOf({
        id: '',
        title: '',
        subtaskModelProviderIds: patch.subtaskModelProviderIds,
      }),
      llmSlot: String(patch.llmSlot || '').trim(),
      subtaskLlmSlots: botSubtaskLlmSlotsOf({
        id: '',
        title: '',
        subtaskLlmSlots: patch.subtaskLlmSlots,
      }),
      workspaceDevice: device,
      workspaceDeviceLabel: label,
      provisionWorkspace: provision,
      channelSlots: botChannelSlotsOf({
        id: '',
        title: '',
        channelSlots: patch.channelSlots,
      }),
      wakeSlots: botWakeSlotsOf({
        id: '',
        title: '',
        wakeSlots: patch.wakeSlots,
      }),
    }),
  })
  const body = await parseApiResponse<BotListItem>(res)
  const got = botIdOf(body)
  if (!got) throw new Error('未返回助手 id')
  return normalizeBot(body, got)
}

export async function deleteBot(id: string): Promise<void> {
  const botId = String(id || '').trim()
  if (!botId) throw new Error('botId 为空')
  const res = await fetch(apiUrl('/api/bots/' + encodeURIComponent(botId)), {
    method: 'DELETE',
    credentials: 'include',
  })
  await parseApiResponse(res)
}

export async function updateBot(id: string, patch: BotPatch): Promise<BotListItem> {
  const botId = String(id || '').trim()
  if (!botId) throw new Error('botId 为空')
  const bodyPatch: BotPatch = {}
  if (patch.title !== undefined) bodyPatch.title = String(patch.title || '').trim()
  if (patch.duty !== undefined) bodyPatch.duty = String(patch.duty || '').trim()
  if (patch.status !== undefined) bodyPatch.status = String(patch.status || '').trim()
  if (patch.nextWakeAt !== undefined) bodyPatch.nextWakeAt = String(patch.nextWakeAt || '').trim()
  if (patch.wakeText !== undefined) bodyPatch.wakeText = String(patch.wakeText || '').trim()
  if (patch.wakeCron !== undefined) bodyPatch.wakeCron = normalizeWakeCron(patch.wakeCron)
  if (patch.avatarUrl !== undefined) bodyPatch.avatarUrl = String(patch.avatarUrl || '').trim()
  if (patch.modelProviderId !== undefined) {
    bodyPatch.modelProviderId = String(patch.modelProviderId || '').trim()
  }
  if (patch.subtaskModelProviderIds !== undefined) {
    bodyPatch.subtaskModelProviderIds = botSubtaskModelProviderIdsOf({
      id: '',
      title: '',
      subtaskModelProviderIds: patch.subtaskModelProviderIds,
    })
  }
  if (patch.llmSlot !== undefined) {
    bodyPatch.llmSlot = String(patch.llmSlot || '').trim()
  }
  if (patch.subtaskLlmSlots !== undefined) {
    bodyPatch.subtaskLlmSlots = botSubtaskLlmSlotsOf({
      id: '',
      title: '',
      subtaskLlmSlots: patch.subtaskLlmSlots,
    })
  }
  if (patch.channelSlots !== undefined) {
    bodyPatch.channelSlots = botChannelSlotsOf({
      id: '',
      title: '',
      channelSlots: patch.channelSlots,
    })
  }
  if (patch.wakeSlots !== undefined) {
    bodyPatch.wakeSlots = botWakeSlotsOf({
      id: '',
      title: '',
      wakeSlots: patch.wakeSlots,
    })
  }
  if (patch.fastMode !== undefined) {
    bodyPatch.fastMode = Boolean(patch.fastMode)
  }
  const res = await fetch(apiUrl('/api/bots/' + encodeURIComponent(botId)), {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    credentials: 'include',
    body: JSON.stringify(bodyPatch),
  })
  const body = await parseApiResponse<BotListItem>(res)
  return normalizeBot(body, botId)
}

