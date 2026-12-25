/**
 * 助手设置弹窗的纯模型（P108-1 从 HostBotSettingsModal 抽出）：
 * 标题/分类文案、模型下拉文案、目录滚动定位、页签与「待合并」角标。
 * 纯函数、无 React/DOM 依赖，便于单测。
 */
import type { BotSettingsTab } from '@/features/plugin-center/BotPluginSections'
import { modelOptionsEmptyText } from '../modelOptionsMessage'

export type HostBotModelOption = { value: string; label: string }

export type HostBotChannelSlotOption = {
  value: string
  label: string
  /** 其他助手也绑了该插槽时的提示（可多绑）。 */
  occupiedBy?: string
}

export type HostBotModalMode = 'create' | 'edit'

export const SETTINGS_SCROLL_SPY_OFFSET = 24

export const BOT_SETTINGS_TAB_ENTRIES = [
  { id: 'bot', label: 'bot设置' },
  { id: 'plugins', label: '插件设置' },
  { id: 'installed', label: '本地' },
  { id: 'store', label: '商店' },
  { id: 'mrs', label: '待合并' },
] as const satisfies ReadonlyArray<{ id: BotSettingsTab; label: string }>

/** 新建助手弹窗用「新建助手」，已有助手设置用「助手」。 */
export function settingsCategoryLabel(mode: HostBotModalMode): string {
  return mode === 'create' ? '新建助手' : '助手'
}

/** 模型 / 模型插槽两个 Combobox 的空态与占位文案。 */
export function settingsModelCopy(
  loading: boolean,
  error: string,
  loadingText: string,
  placeholder: string,
): { empty: string; placeholder: string } {
  return {
    empty: modelOptionsEmptyText(error),
    placeholder: loading ? loadingText : placeholder,
  }
}

/** 根据滚动位置算出当前高亮的目录项：只看可见行，取 offsetTop <= scrollTop + 24 的最后一行。 */
export function activeSettingsSectionId<T extends { id: string }>(
  rows: ReadonlyArray<T>,
  visible: (id: string) => boolean,
  offsetOf: (id: string) => number | undefined,
  scrollTop: number,
  fallbackId: string,
): string {
  const top = scrollTop + SETTINGS_SCROLL_SPY_OFFSET
  let current = rows[0]?.id || fallbackId
  for (const row of rows) {
    if (!visible(row.id)) continue
    const offset = offsetOf(row.id)
    if (offset !== undefined && offset <= top) current = row.id
  }
  return current
}

/** 只有「待合并」页签显示计数角标；其它页签或 0 条不显示。 */
export function tabPendingCount(tab: BotSettingsTab, pendingCount: number): number {
  return tab === 'mrs' && pendingCount > 0 ? pendingCount : 0
}
