/** 助手设置表单模型（P52-B 从 HostBotList 抽出）：列表项 ↔ 表单值 ↔ 创建/更新载荷。 */
import {
  botAvatarOf,
  botChannelSlotsOf,
  botDutyOf,
  botListTitle,
  botLlmSlotOf,
  botModelProviderIdOf,
  botSubtaskLlmSlotsOf,
  botSubtaskModelProviderIdsOf,
  botWakeSlotsOf,
  botWorkspaceDeviceLabelOf,
  botWorkspaceDeviceOf,
  type BotListItem,
} from '../botListApi'
import { botSubmitFailureText } from './botSubmitFailureText'

export type HostBotFormValues = {
  title: string
  duty: string
  avatar: string
  modelProviderId: string
  subtaskModelProviderIds: string[]
  llmSlot: string
  subtaskLlmSlots: string[]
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
  llmSlot: string
  subtaskLlmSlots: string[]
  channelSlots: string[]
  wakeSlots: string[]
  workspaceDevice: string
  workspaceDeviceLabel: string
  provisionWorkspace: string
}

export type HostBotUpdatePayload = {
  title: string
  duty: string
  avatarUrl: string
  modelProviderId: string
  subtaskModelProviderIds: string[]
  llmSlot: string
  subtaskLlmSlots: string[]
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
    llmSlot: botLlmSlotOf(item),
    subtaskLlmSlots: botSubtaskLlmSlotsOf(item),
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
    llmSlot: form.llmSlot,
    subtaskLlmSlots: form.subtaskLlmSlots,
    channelSlots: form.channelSlots,
    wakeSlots: form.wakeSlots,
    workspaceDevice: String(form.workspaceDevice || '').trim(),
    workspaceDeviceLabel,
    // 没选现成机器时让服务端直接为这个助手拉起一台自己的云桌面。
    provisionWorkspace: String(form.workspaceDevice || '').trim() ? '' : 'ubuntu',
  }
}

export function botUpdatePayload(form: HostBotFormValues): HostBotUpdatePayload {
  return {
    title: form.title,
    duty: form.duty,
    avatarUrl: form.avatar,
    modelProviderId: form.modelProviderId,
    subtaskModelProviderIds: form.subtaskModelProviderIds,
    llmSlot: form.llmSlot,
    subtaskLlmSlots: form.subtaskLlmSlots,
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

/**
 * P86-A：保存失败文案改为委托 `botSubmitFailureText`，按错误特征给出中文原因与下一步；
 * 函数名与签名保持不变（`HostBotList` 的 toast 调用点无需改动）。
 */
export function botSubmitErrorText(mode: 'create' | 'edit', error: unknown): string {
  return botSubmitFailureText(mode, error)
}
