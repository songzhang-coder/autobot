import type { BotSettingsTab } from '@/features/plugin-center/BotPluginSections'

export const BASE_TOC = [
  { id: 'profile', title: '资料' },
  { id: 'workspace', title: '工作环境' },
  { id: 'channel', title: 'channel' },
  { id: 'wake', title: 'wake' },
  { id: 'model', title: '模型' },
  { id: 'duty', title: '岗位职责' },
] as const

export type BotSettingsSectionId = (typeof BASE_TOC)[number]['id']

export type SettingHit = {
  id: string
  section: BotSettingsSectionId
  title: string
  desc?: string
  keywords?: string
}

export type SettingsTocRow = { id: string }

export function matchText(hay: string, q: string): boolean {
  return hay.toLowerCase().includes(q.toLowerCase())
}

/** 勾选/取消勾选多选列表中的一项，保持其余项顺序。 */
export function toggleId(list: string[], id: string): string[] {
  return list.includes(id) ? list.filter((row) => row !== id) : [...list, id]
}

/** 弹窗左侧目录：新建/助手页签用基础目录，插件页签用插件目录，其它页签为空。 */
export function settingsTocFor<T extends SettingsTocRow>(
  botId: string | undefined,
  tab: BotSettingsTab,
  extraToc: T[],
): ReadonlyArray<SettingsTocRow & { title?: string }> {
  if (!botId || tab === 'bot') return [...BASE_TOC]
  if (tab === 'plugins') return extraToc
  return []
}

export function buildSettingsCatalog(mode: 'create' | 'edit'): SettingHit[] {
  return [
    {
      id: 'env',
      section: 'profile',
      title: '所在环境',
      keywords: '环境 工作环境',
    },
    {
      id: 'name',
      section: 'profile',
      title: '名称',
      keywords: '名字 标题',
    },
    {
      id: 'avatar',
      section: 'profile',
      title: '头像',
      desc: '点击头像或按钮更换；正方形图片效果更好',
    },
    {
      id: 'workspace',
      section: 'workspace',
      title: '目标环境',
      desc:
        mode === 'create'
          ? '创建助手必须选择一台可用工作环境'
          : '迁移会拷贝岗位目录与记忆到目标机，并改助手绑定',
      keywords: '工作环境 迁移',
    },
    {
      id: 'channel',
      section: 'channel',
      title: 'channel',
      desc: '把插件登记的 IM / 机器人插槽绑到本助手；同一插槽可多助手同时绑，入站 WS 复制到每一份。',
      keywords: '通道 channel IM 机器人 插槽 复制',
    },
    {
      id: 'wake',
      section: 'wake',
      title: 'wake',
      desc: '入站只进下次醒来词；同一插槽可多助手同时绑，各自 append 唤醒词。',
      keywords: '唤醒 wake IM 插槽 append',
    },
    {
      id: 'fast-mode',
      section: 'model',
      title: '快速模式',
      desc: '开启后本尊主会话走追加协议；默认关闭，不影响现有助手',
      keywords: '快速模式 快慢机 realtime append',
    },
    {
      id: 'main-model',
      section: 'model',
      title: '主 bot 模型',
      desc: '主会话模型（含 Realtime 语音）；长任务另选',
      keywords: '模型 llm realtime 语音',
    },
    {
      id: 'subtask-model',
      section: 'model',
      title: '长任务模型',
      desc: '可多选；每新建一条长任务按勾选顺序轮询一台。不选则与主 bot 相同。',
      keywords: '子任务 长任务',
    },
    {
      id: 'llm-slot',
      section: 'model',
      title: '主模型插槽',
      desc: '绑定插件登记的模型插槽；由插件把所选服务商写入会话模型键。不选时用网关默认模型',
      keywords: '模型插槽 llm slot 主模型',
    },
    {
      id: 'subtask-llm-slots',
      section: 'model',
      title: '长任务模型池',
      desc: '可多选；每新建一条长任务按勾选顺序轮询一条插槽。不选则与主模型相同。',
      keywords: '长任务 子任务 模型池 插槽 轮询',
    },
    {
      id: 'duty',
      section: 'duty',
      title: '职责说明',
      desc: '每轮都会带上，写清边界与默认动作',
      keywords: '岗位 职责 prompt',
    },
  ]
}

/** 返回命中搜索的设置 id 集合；查询为空返回 null（表示不过滤）。 */
export function visibleSettingIdsFor(
  catalog: SettingHit[],
  query: string,
): Set<string> | null {
  const q = query.trim().toLowerCase()
  if (!q) return null
  const ids = new Set<string>()
  for (const row of catalog) {
    const sectionTitle = BASE_TOC.find((t) => t.id === row.section)?.title || ''
    const blob = [row.title, row.desc || '', row.keywords || '', sectionTitle].join(' ')
    if (matchText(blob, q)) ids.add(row.id)
  }
  return ids
}

/** 分区是否应显示：插件分目录始终显示；搜索时看分区内是否有命中项。 */
export function sectionHasVisibleHit(
  sectionId: string,
  extraToc: ReadonlyArray<SettingsTocRow>,
  catalog: SettingHit[],
  visibleIds: Set<string> | null,
): boolean {
  if (extraToc.some((row) => row.id === sectionId)) return true
  if (!visibleIds) return true
  return catalog.some((row) => row.section === sectionId && visibleIds.has(row.id))
}

export function settingHasVisibleHit(id: string, visibleIds: Set<string> | null): boolean {
  return !visibleIds || visibleIds.has(id)
}

export function settingsDialogTitle(botId: string | undefined, tab: BotSettingsTab): string {
  if (!botId) return '新建助手'
  if (tab === 'plugins') return '插件设置'
  if (tab === 'installed') return '本地'
  if (tab === 'store') return '商店'
  if (tab === 'mrs') return '待合并'
  return 'bot设置'
}

export function settingsSearchPlaceholder(tab: BotSettingsTab): string {
  if (tab === 'plugins') return '搜索插件设置'
  if (tab === 'installed') return '搜索本地插件'
  if (tab === 'store') return '搜索商店插件'
  if (tab === 'mrs') return '搜索待合并'
  return '搜索 bot 设置'
}

export function noSettingsSearchHits(
  query: string,
  botTab: boolean,
  pluginTab: boolean,
  visibleIds: Set<string> | null,
  extraTocLength: number,
): boolean {
  return Boolean(
    query.trim() &&
      ((botTab && visibleIds && visibleIds.size === 0) ||
        (pluginTab && extraTocLength === 0)),
  )
}

export function settingsSubmitDisabled(
  mode: 'create' | 'edit',
  saving: boolean,
  migrating: boolean,
  workspaceDevice: string,
  workspaceOptionsLoading: boolean,
  workspaceOptionCount: number,
): boolean {
  return (
    saving ||
    migrating ||
    (mode === 'create' &&
      (!workspaceDevice || workspaceOptionsLoading || !workspaceOptionCount))
  )
}
