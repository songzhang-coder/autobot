import { describe, expect, it } from 'bun:test'
import {
  BOT_SETTINGS_TAB_ENTRIES,
  activeSettingsSectionId,
  settingsCategoryLabel,
  settingsModelCopy,
  tabPendingCount,
} from './botSettingsModalModel'

describe('botSettingsModalModel', () => {
  it('labels create vs edit settings category', () => {
    expect(settingsCategoryLabel('create')).toBe('新建助手')
    expect(settingsCategoryLabel('edit')).toBe('助手')
  })

  it('maps model combobox loading/error copy', () => {
    expect(settingsModelCopy(false, '', '加载模型…', '选择模型服务')).toEqual({
      empty: '还没有配置模型服务商；不选择时使用网关默认模型（部署配置的环境变量 LLM_*）',
      placeholder: '选择模型服务',
    })
    expect(settingsModelCopy(true, '', '加载模型插槽…', '选择模型插槽')).toEqual({
      empty: '还没有配置模型服务商；不选择时使用网关默认模型（部署配置的环境变量 LLM_*）',
      placeholder: '加载模型插槽…',
    })
    expect(settingsModelCopy(false, '插件未安装: llm', '加载模型…', '选择模型服务').empty).toContain(
      '未安装 llm 插件',
    )
    expect(settingsModelCopy(false, 'boom', '加载模型…', '选择模型服务').empty).toBe('boom')
  })

  it('picks the active TOC row inside the scroll spy offset and skips hidden rows', () => {
    const rows = [
      { id: 'profile', title: '资料' },
      { id: 'workspace', title: '工作环境' },
      { id: 'model', title: '模型' },
    ]
    const offsets: Record<string, number> = { profile: 0, workspace: 100, model: 300 }
    const visible = () => true
    // scrollTop + 24 >= offsetTop 的最后一行
    expect(activeSettingsSectionId(rows, visible, (id) => offsets[id], 0, 'fallback')).toBe('profile')
    expect(activeSettingsSectionId(rows, visible, (id) => offsets[id], 80, 'fallback')).toBe('workspace')
    expect(activeSettingsSectionId(rows, visible, (id) => offsets[id], 280, 'fallback')).toBe('model')
    // 隐藏的行不会成为当前项
    expect(
      activeSettingsSectionId(rows, (id) => id !== 'workspace', (id) => offsets[id], 80, 'fallback'),
    ).toBe('profile')
    // 没有可测元素时退回目录首项或兜底
    expect(activeSettingsSectionId(rows, visible, () => undefined, 999, 'fallback')).toBe('profile')
    expect(activeSettingsSectionId([], visible, () => undefined, 0, 'profile')).toBe('profile')
  })

  it('orders the modal tabs and only badges pending merge requests on mrs', () => {
    expect(BOT_SETTINGS_TAB_ENTRIES.map((row) => row.id)).toEqual([
      'bot',
      'plugins',
      'installed',
      'store',
      'mrs',
    ])
    expect(BOT_SETTINGS_TAB_ENTRIES.map((row) => row.label)).toEqual([
      'bot设置',
      '插件设置',
      '本地',
      '商店',
      '待合并',
    ])
    expect(tabPendingCount('mrs', 3)).toBe(3)
    expect(tabPendingCount('mrs', 0)).toBe(0)
    expect(tabPendingCount('bot', 3)).toBe(0)
  })
})
