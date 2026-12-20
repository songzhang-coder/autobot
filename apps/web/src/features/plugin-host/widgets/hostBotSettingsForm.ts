/** 助手设置表单模型（P52-B 从 HostBotList 抽出）：列表项 ↔ 表单值 ↔ 创建/更新载荷。 */
import {
  botAvatarOf,
  botChannelSlotsOf,
  botDutyOf,
  botListTitle,
  botModelProviderIdOf,
  botSubtaskModelProviderIdsOf,
  botWakeSlotsOf,
  botWorkspaceDeviceLabelOf,
  botWorkspaceDeviceOf,
  type BotListItem,
} from '../botListApi'

export type HostBotFormValues = {
  title: string
  duty: string
  avatar: string
  modelProviderId: string
  subtaskModelProviderIds: string[]
  fastMode: boolean
  channelSlots: string[]
  wakeSlots: string[]
  workspaceDevice: string
  currentWorkspaceDevice: string
  currentWorkspaceLabel: string
}

export type HostBotCreatePayload = {
  title: string
  duty: string
  avatarUrl: string
  modelProviderId: string
  subtaskModelProviderIds: string[]
  channelSlots: string[]
  wakeSlots: string[]
  workspaceDevice: string
  workspaceDeviceLabel: string
}

export type HostBotUpdatePayload = {
  title: string
  duty: string
  avatarUrl: string
  modelProviderId: string
  subtaskModelProviderIds: string[]
  fastMode: boolean
  channelSlots: string[]
  wakeSlots: string[]
}

export function botFormForItem(item: BotListItem): HostBotFormValues {
  const device = botWorkspaceDeviceOf(item)
  return {
    title: botListTitle(item),
    duty: botDutyOf(item),
    avatar: botAvatarOf(item),
    modelProviderId: botModelProviderIdOf(item),
    subtaskModelProviderIds: botSubtaskModelProviderIdsOf(item),
    fastMode: Boolean(item.fastMode),
    channelSlots: botChannelSlotsOf(item),
    wakeSlots: botWakeSlotsOf(item),
    workspaceDevice: device,
    currentWorkspaceDevice: device,
    currentWorkspaceLabel: botWorkspaceDeviceLabelOf(item) || device,
  }
}

export function botCreatePayload(
  form: HostBotFormValues,
  workspaceDeviceLabel: string,
): HostBotCreatePayload {
  return {
    title: form.title,
    duty: form.duty,
    avatarUrl: form.avatar,
    modelProviderId: form.modelProviderId,
    subtaskModelProviderIds: form.subtaskModelProviderIds,
    channelSlots: form.channelSlots,
    wakeSlots: form.wakeSlots,
    workspaceDevice: form.workspaceDevice,
    workspaceDeviceLabel,
  }
}

export function botUpdatePayload(form: HostBotFormValues): HostBotUpdatePayload {
  return {
    title: form.title,
    duty: form.duty,
    avatarUrl: form.avatar,
    modelProviderId: form.modelProviderId,
    subtaskModelProviderIds: form.subtaskModelProviderIds,
    fastMode: form.fastMode,
    channelSlots: form.channelSlots,
    wakeSlots: form.wakeSlots,
  }
}

export function botWorkspaceValidationError(
  workspaceOptionCount: number,
  target: string,
): string | null {
  if (String(target || '').trim()) return null
  return workspaceOptionCount
    ? '请选择工作环境'
    : '请先在远控设置添加可用环境，再创建助手'
}

export function botSubmitErrorText(mode: 'create' | 'edit', error: unknown): string {
  const raw = error instanceof Error && error.message.trim() ? error.message.trim() : String(error || '').trim()
  return (mode === 'create' ? '创建失败: ' : '保存失败: ') + (raw || '未知错误')
}
