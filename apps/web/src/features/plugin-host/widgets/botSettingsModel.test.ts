import { describe, expect, it } from 'bun:test'
import {
  BASE_TOC,
  buildSettingsCatalog,
  matchText,
  noSettingsSearchHits,
  sectionHasVisibleHit,
  settingHasVisibleHit,
  settingsDialogTitle,
  settingsSearchPlaceholder,
  settingsSubmitDisabled,
  settingsTocFor,
  toggleId,
  visibleSettingIdsFor,
} from './botSettingsModel'

describe('botSettingsModel', () => {
  it('matches text case-insensitively', () => {
    expect(matchText('主 bot 模型', 'BOT')).toBe(true)
    expect(matchText('Main Model', 'model')).toBe(true)
    expect(matchText('资料', '模型')).toBe(false)
  })

  it('toggles ids without mutating input and keeps order', () => {
    const original = ['a', 'b']
    expect(toggleId(original, 'c')).toEqual(['a', 'b', 'c'])
    expect(toggleId(original, 'a')).toEqual(['b'])
    expect(original).toEqual(['a', 'b'])
  })

  it('builds toc per bot id and tab', () => {
    const extra = [{ id: 'plug-1', title: '插件一' }]
    expect(settingsTocFor('', 'bot', extra)).toEqual([...BASE_TOC])
    expect(settingsTocFor('bot-1', 'bot', extra)).toEqual([...BASE_TOC])
    expect(settingsTocFor('bot-1', 'plugins', extra)).toEqual(extra)
    expect(settingsTocFor('bot-1', 'installed', extra)).toEqual([])
  })

  it('builds catalog with create/edit differences', () => {
    const createCatalog = buildSettingsCatalog('create')
    const editCatalog = buildSettingsCatalog('edit')
    expect(createCatalog).toHaveLength(12)
    expect(createCatalog.find((row) => row.id === 'llm-slot')?.section).toBe('model')
    expect(createCatalog.find((row) => row.id === 'subtask-llm-slots')?.section).toBe('model')
    expect(editCatalog.find((row) => row.id === 'workspace')?.desc).toContain('迁移')
    expect(createCatalog.find((row) => row.id === 'workspace')?.desc).toContain('必须选择')
    expect(createCatalog.find((row) => row.id === 'main-model')?.section).toBe('model')
  })

  it('filters setting ids by query across title/desc/keywords/section title', () => {
    const catalog = buildSettingsCatalog('edit')
    expect(visibleSettingIdsFor(catalog, '')).toBeNull()
    expect(visibleSettingIdsFor(catalog, '   ')).toBeNull()
    const modelHits = visibleSettingIdsFor(catalog, '模型')
    expect(modelHits?.has('main-model')).toBe(true)
    expect(modelHits?.has('duty')).toBe(false)
    const sectionHits = visibleSettingIdsFor(catalog, '岗位职责')
    expect(sectionHits?.has('duty')).toBe(true)
    expect(visibleSettingIdsFor(catalog, '不存在的词')?.size).toBe(0)
  })

  it('decides section visibility with extra toc and search hits', () => {
    const catalog = buildSettingsCatalog('edit')
    const extra = [{ id: 'plug-1' }]
    const none = new Set<string>()
    expect(sectionHasVisibleHit('profile', extra, catalog, none)).toBe(false)
    expect(sectionHasVisibleHit('plug-1', extra, catalog, none)).toBe(true)
    expect(sectionHasVisibleHit('model', extra, catalog, visibleSettingIdsFor(catalog, '模型'))).toBe(true)
    expect(sectionHasVisibleHit('profile', extra, catalog, null)).toBe(true)
    expect(settingHasVisibleHit('duty', none)).toBe(false)
    expect(settingHasVisibleHit('duty', null)).toBe(true)
  })

  it('derives dialog titles and search placeholders', () => {
    expect(settingsDialogTitle('', 'bot')).toBe('新建助手')
    expect(settingsDialogTitle('bot-1', 'plugins')).toBe('插件设置')
    expect(settingsDialogTitle('bot-1', 'installed')).toBe('本地')
    expect(settingsDialogTitle('bot-1', 'store')).toBe('商店')
    expect(settingsDialogTitle('bot-1', 'mrs')).toBe('待合并')
    expect(settingsDialogTitle('bot-1', 'bot')).toBe('bot设置')
    expect(settingsSearchPlaceholder('plugins')).toBe('搜索插件设置')
    expect(settingsSearchPlaceholder('installed')).toBe('搜索本地插件')
    expect(settingsSearchPlaceholder('store')).toBe('搜索商店插件')
    expect(settingsSearchPlaceholder('mrs')).toBe('搜索待合并')
    expect(settingsSearchPlaceholder('bot')).toBe('搜索 bot 设置')
  })

  it('detects empty search results', () => {
    expect(noSettingsSearchHits('', true, false, new Set(), 0)).toBe(false)
    expect(noSettingsSearchHits('zzz', true, false, new Set(), 0)).toBe(true)
    expect(noSettingsSearchHits('zzz', false, true, null, 0)).toBe(true)
    expect(noSettingsSearchHits('zzz', false, true, null, 2)).toBe(false)
    expect(noSettingsSearchHits('zzz', true, false, null, 0)).toBe(false)
  })

  it('computes submit disabled state', () => {
    expect(settingsSubmitDisabled('create', false, false, 'dev-1', false, 2)).toBe(false)
    expect(settingsSubmitDisabled('create', true, false, 'dev-1', false, 2)).toBe(true)
    expect(settingsSubmitDisabled('create', false, true, 'dev-1', false, 2)).toBe(true)
    expect(settingsSubmitDisabled('create', false, false, '', false, 2)).toBe(true)
    expect(settingsSubmitDisabled('create', false, false, 'dev-1', true, 2)).toBe(true)
    expect(settingsSubmitDisabled('create', false, false, 'dev-1', false, 0)).toBe(true)
    expect(settingsSubmitDisabled('edit', false, false, '', false, 0)).toBe(false)
  })
})
