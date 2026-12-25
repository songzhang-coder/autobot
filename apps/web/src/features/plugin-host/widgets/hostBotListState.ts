/**
 * 助手列表状态纯模型（P104-2 从 HostBotList 抽出）：
 * 列表行合并、选项收口、变更快照与文案，不依赖 React，可直接单测。
 */
import {
  botDutyOf,
  botIdOf,
  botSessionIdOf,
  botTasksOf,
  type BotListItem,
} from '../botListApi'
import type { HostTerminalRow } from '../hostTerminalsApi'
import type { BotWakeChanged } from '../botWakeBus'
import type { HostBotWorkspaceOption } from './HostBotSettingsModal'

export type HostBotSettingsOpen = {
  mode: 'create' | 'edit'
  title: string
}

export type HostBotsChange = {
  count: number
  loading: boolean
  sessionIds: string[]
  bots: BotListItem[]
  /** 正在迁移工作环境的助手 id；输入与唤醒需锁定。 */
  migratingBotId: string
}

/** 选项行只关心 value（模型/通道插槽/唤醒插槽共用）。 */
export type HostBotOptionRow = { value: string }

/** 单个助手写回列表：已有同 id 行原位替换，新助手插到最前。 */
export function replaceBotInList(prev: BotListItem[], bot: BotListItem): BotListItem[] {
  const id = botIdOf(bot)
  if (prev.some((row) => botIdOf(row) === id)) {
    return prev.map((row) => (botIdOf(row) === id ? bot : row))
  }
  return [bot, ...prev]
}

/** 插件 append 唤醒词后，把块表/下次醒来字段写回对应助手行。 */
export function applyBotWakeChanged(prev: BotListItem[], patch: BotWakeChanged): BotListItem[] {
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
}

/** 长任务回合开始/结束：把 running 写回对应助手行里的任务项。 */
export function applyBotSessionRunning(
  prev: BotListItem[],
  sessionId: string,
  running: boolean,
): BotListItem[] {
  let touched = false
  const next = prev.map((bot) => {
    const tasks = botTasksOf(bot)
    const hit = tasks.find((task) => task.sessionId === sessionId)
    if (!hit || !!hit.running === running) return bot
    touched = true
    return {
      ...bot,
      tasks: tasks.map((task) =>
        task.sessionId === sessionId ? { ...task, running } : task,
      ),
    }
  })
  return touched ? next : prev
}

/** 上报给宿主左栏的助手摘要：只报助手本尊会话，长任务走普通聊天列。 */
export function botsChangeSnapshot(
  bots: BotListItem[],
  loading: boolean,
  migrating: boolean,
  editId: string,
): HostBotsChange {
  const listedMigrating = bots.find((row) => row.migrating)
  return {
    count: bots.length,
    loading,
    sessionIds: bots.map((row) => botSessionIdOf(row)).filter(Boolean),
    bots,
    migratingBotId: listedMigrating
      ? botIdOf(listedMigrating)
      : migrating
        ? String(editId || '').trim()
        : '',
  }
}

/** 值班入口默认打开的助手：优先职责为空的第一位，否则第一位。 */
export function dutyTargetBot(bots: BotListItem[]): BotListItem | undefined {
  const emptyDuty = bots.find((row) => !botDutyOf(row).trim())
  return emptyDuty || bots[0]
}

/** 远控设备列表 → 按 id 索引 + 可用工作环境选项。 */
export function workspaceOptionsFromTerminals(terminals: HostTerminalRow[]): {
  terminalsById: Record<string, HostTerminalRow>
  options: HostBotWorkspaceOption[]
} {
  const terminalsById: Record<string, HostTerminalRow> = {}
  for (const row of terminals) {
    if (row.id) terminalsById[row.id] = row
  }
  const options: HostBotWorkspaceOption[] = terminals
    .filter((row) => row.workspaceOk || row.provisionedBy === 'platform')
    .map((row) => ({
      value: row.id,
      label: row.displayName || row.label || row.id,
    }))
  return { terminalsById, options }
}

/** 选项目录刷新后，把已勾选但已失效的 id 过滤掉（勾选态里看不见，保存时却会带上）。 */
export function keepValidOptionIds(ids: string[], rows: HostBotOptionRow[]): string[] {
  const valid = new Set(rows.map((row) => row.value))
  return ids.filter((id) => valid.has(id))
}

/** 单个模型服务商 id 的同样收口：已失效清空，空值保持空值。 */
export function keepValidModelProviderId(id: string, rows: HostBotOptionRow[]): string {
  const valid = new Set(rows.map((row) => row.value))
  return id && !valid.has(id) ? '' : id
}

/** 单个模型插槽 id 的同样收口：已失效清空，空值保持空值。 */
export function keepValidLlmSlot(slot: string, rows: HostBotOptionRow[]): string {
  const valid = new Set(rows.map((row) => row.value))
  const cur = String(slot || '').trim()
  return cur && !valid.has(cur) ? '' : cur
}

/** 工作环境显示名：找不到选项时退回设备 id。 */
export function workspaceLabelFor(
  options: { value: string; label?: string }[],
  device: string,
): string {
  const id = String(device || '').trim()
  if (!id) return ''
  return options.find((row) => row.value === id)?.label || id
}

/** 新建助手时只有一个可用工作环境就预选；不是恰好一个返回 null（调用方不写状态）。 */
export function singleWorkspaceDevice(rows: HostBotWorkspaceOption[]): string | null {
  if (rows.length !== 1) return null
  return rows[0].value
}

/** 迁移工作环境成功后的 toast 文案。 */
export function migrateWorkspaceToastText(label: string, filesCopied: number): string {
  return filesCopied > 0
    ? `已迁移到 ${label}（${filesCopied} 个文件）`
    : `已切换到 ${label}`
}

/** 迁移成功后写回列表行：清 migrating 并落新工作环境字段。 */
export function migratedBotRow(
  base: BotListItem,
  migrated: { workspaceDevice: string; workspaceDeviceLabel: string },
): BotListItem {
  return {
    ...base,
    migrating: false,
    workspaceDevice: migrated.workspaceDevice,
    workspaceDeviceLabel: migrated.workspaceDeviceLabel,
  }
}
