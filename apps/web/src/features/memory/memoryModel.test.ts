import { describe, expect, test } from 'bun:test'
import {
  MEMORY_LAYERS,
  formatMemoryAbsoluteTime,
  formatMemoryRelativeTime,
  isMemorySettingsPath,
  memoryEmptyHint,
  memoryLayerHint,
  memoryLayerLabel,
  memoryQueryString,
  memorySourceLabel,
  memoryValidationError,
  normalizeMemoryLayer,
} from './memoryModel'

describe('memoryModel layers and labels', () => {
  test('exposes the three fixed layers with Chinese labels and hints', () => {
    expect(MEMORY_LAYERS.map((row) => row.value)).toEqual(['profile', 'projects', 'episodic'])
    expect(memoryLayerLabel('profile')).toBe('常驻（profile）')
    expect(memoryLayerLabel('projects')).toBe('项目（projects）')
    expect(memoryLayerLabel('episodic')).toBe('情景（episodic）')
    expect(memoryLayerHint('profile')).toContain('始终注入')
    expect(memoryLayerHint('projects')).toContain('关键词')
    expect(memoryLayerHint('episodic')).toContain('检索')
    expect(memoryLayerLabel('weird')).toBe('weird')
    expect(normalizeMemoryLayer(' Profile ')).toBe('profile')
    expect(normalizeMemoryLayer('unknown')).toBe('')
  })

  test('labels memory sources without pretending unknown ones are agent written', () => {
    expect(memorySourceLabel('web')).toContain('网页')
    expect(memorySourceLabel('agent')).toContain('智能体')
    expect(memorySourceLabel('cli')).toContain('命令行')
    expect(memorySourceLabel('api')).toContain('接口')
    expect(memorySourceLabel('custom-plugin')).toBe('custom-plugin')
    expect(memorySourceLabel('')).toBe('未知来源')
  })
})

describe('memoryModel time formatting', () => {
  const now = 1_800_001_000
  test('formats relative times with injected now (no future wall clock fixture)', () => {
    expect(formatMemoryRelativeTime(now, now)).toBe('刚刚')
    expect(formatMemoryRelativeTime(now - 30, now)).toBe('刚刚')
    expect(formatMemoryRelativeTime(now - 120, now)).toBe('2 分钟前')
    expect(formatMemoryRelativeTime(now - 7200, now)).toBe('2 小时前')
    expect(formatMemoryRelativeTime(now - 3 * 86400, now)).toBe('3 天前')
    expect(formatMemoryRelativeTime(now + 120, now)).toBe('刚刚')
    expect(formatMemoryRelativeTime(Number.NaN, now)).toBe('时间未知')
  })

  test('formats absolute UTC timestamps deterministically', () => {
    expect(formatMemoryAbsoluteTime(1_800_000_000)).toBe('2027-01-15 08:00 UTC')
    expect(formatMemoryAbsoluteTime(0)).toBe('时间未知')
  })
})

describe('memoryModel query and validation', () => {
  test('builds query strings with required botId and optional filters', () => {
    expect(memoryQueryString({ botId: 'bot-1', limit: 50 })).toBe('botId=bot-1&limit=50')
    expect(memoryQueryString({ botId: 'bot 1', layer: 'projects', q: '咖啡', limit: 20 })).toBe(
      'botId=bot+1&layer=projects&q=%E5%92%96%E5%95%A1&limit=20',
    )
    expect(memoryQueryString({ botId: 'bot-1', layer: 'all', limit: 200 })).toBe('botId=bot-1&limit=200')
  })

  test('validates layer/key/content/query with Chinese next steps', () => {
    expect(memoryValidationError({ layer: 'profile', key: 'k', content: '内容' })).toBe('')
    const noLayer = memoryValidationError({ layer: 'bad', key: '', content: '内容' })
    expect(noLayer).toContain('记忆层')
    expect(memoryValidationError({ layer: 'profile', key: 'k'.repeat(201), content: '内容' })).toContain('key')
    const empty = memoryValidationError({ layer: 'profile', key: '', content: '   ' })
    expect(empty).toContain('内容')
    expect(empty).toContain('填写')
    expect(memoryValidationError({ layer: 'profile', key: '', content: 'x'.repeat(65537) })).toContain('过长')
    expect(memoryValidationError({ layer: 'profile', key: '', content: 'x', query: 'q'.repeat(201) })).toContain('搜索词')
  })

  test('empty hints differ for first visit, filtered empty, and search empty', () => {
    expect(memoryEmptyHint({ filtered: false, query: '' })).toContain('还没有')
    expect(memoryEmptyHint({ filtered: true, query: '' })).toContain('筛选')
    expect(memoryEmptyHint({ filtered: false, query: '咖啡' })).toContain('没有找到')
    expect(memoryEmptyHint({ filtered: false, query: '咖啡' })).toContain('搜索词')
  })

  test('deep link path check only matches /settings/memory', () => {
    expect(isMemorySettingsPath('/settings/memory')).toBe(true)
    expect(isMemorySettingsPath('/settings/memory/')).toBe(true)
    expect(isMemorySettingsPath('/settings/nodes')).toBe(false)
    expect(isMemorySettingsPath('/settings/memory/abc')).toBe(false)
  })
})
