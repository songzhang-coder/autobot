import { describe, expect, it } from 'bun:test'
import type { BotTemplate } from './botTemplatesApi'
import {
  templateCategoryLabel,
  templateDutyText,
  templateExecConfigHints,
  templateLoadFailureText,
  toolRequirementText,
  wakeCronSummary,
} from './templateModel'

const priceTemplate: BotTemplate = {
  id: 'price-watch',
  name: '网页价格监测',
  desc: '定时抓取商品页价格并记录变化',
  category: 'monitor',
  promptSkills: ['每次唤醒用 exec 调用 curl 抓取商品页', '把价格记录到 prices.json'],
  wakeCron: [{ id: 'daily', expr: '0 9,21 * * *', tz: 'Asia/Shanghai', text: '价格巡检' }],
  tools: [
    {
      name: 'exec',
      required: true,
      defaultEnabled: false,
      note: '默认关闭：需要开启 tools.exec.enabled 并 allow curl',
      configHint: '"tools": {"exec": {"enabled": true, "allow": ["curl"]}}',
    },
    {
      name: 'write_file',
      required: true,
      defaultEnabled: true,
      note: '写入历史价格',
      configHint: '',
    },
  ],
  memoryHints: ['把监测 URL 与阈值写在工作区 AGENTS.md'],
  previewSample: '今日价格 199 元，较上次下降 10 元（示例）',
  boundaries: ['tools.exec.enabled 默认 false，需显式开启', '未实现 Telegram/Webhook 推送'],
  createHints: ['周期唤醒需创建后通过 PATCH /api/bots/{id} 设置'],
}

describe('template model helpers', () => {
  it('labels known categories and falls back for unknown ones', () => {
    expect(templateCategoryLabel('daily')).toBe('日程')
    expect(templateCategoryLabel('monitor')).toBe('监测')
    expect(templateCategoryLabel('dev')).toBe('研发')
    expect(templateCategoryLabel('unknown')).toBe('其他')
    expect(templateCategoryLabel('')).toBe('其他')
  })

  it('formats wake cron entries for display with default timezone', () => {
    expect(wakeCronSummary(priceTemplate.wakeCron)).toEqual([
      'cron 0 9,21 * * * · Asia/Shanghai · 价格巡检',
    ])
    expect(wakeCronSummary([{ id: 'a', expr: '0 9 * * 1-5', tz: '', text: '' }])).toEqual([
      'cron 0 9 * * 1-5 · Asia/Shanghai',
    ])
    expect(wakeCronSummary([])).toEqual([])
  })

  it('describes required and default-enabled tool states honestly', () => {
    expect(toolRequirementText(priceTemplate.tools[0])).toBe('exec：需要开启（默认关闭）')
    expect(toolRequirementText(priceTemplate.tools[1])).toBe('write_file：需要开启（默认已开启）')
    expect(
      toolRequirementText({
        name: 'read_file',
        required: false,
        defaultEnabled: true,
        note: '',
        configHint: '',
      }),
    ).toBe('read_file：可选（默认已开启）')
    expect(
      toolRequirementText({
        name: 'exec',
        required: false,
        defaultEnabled: false,
        note: '',
        configHint: '',
      }),
    ).toBe('exec：可选（默认关闭）')
  })

  it('builds prefilled duty text from prompt skills and boundaries without inventing fields', () => {
    const duty = templateDutyText(priceTemplate)
    expect(duty).toContain('你是「网页价格监测」助手：定时抓取商品页价格并记录变化')
    expect(duty).toContain('岗位要求：')
    expect(duty).toContain('- 每次唤醒用 exec 调用 curl 抓取商品页')
    expect(duty).toContain('- 把价格记录到 prices.json')
    expect(duty).toContain('能力边界')
    expect(duty).toContain('- tools.exec.enabled 默认 false，需显式开启')
    expect(duty).toContain('- 未实现 Telegram/Webhook 推送')
    expect(duty.trim()).toBe(duty)
  })

  it('handles templates without promptSkills or boundaries', () => {
    const duty = templateDutyText({
      ...priceTemplate,
      promptSkills: [],
      boundaries: [],
    })
    expect(duty).toBe('你是「网页价格监测」助手：定时抓取商品页价格并记录变化')
  })

  it('returns only non-empty exec config hints for display text', () => {
    expect(templateExecConfigHints(priceTemplate)).toEqual([
      'exec： "tools": {"exec": {"enabled": true, "allow": ["curl"]}}',
    ])
    expect(templateExecConfigHints({ ...priceTemplate, tools: [] })).toEqual([])
  })

  it('turns template loading failures into actionable Chinese messages', () => {
    expect(templateLoadFailureText(new Error('unauthenticated'))).toBe(
      '加载模板失败：登录状态已失效，请重新登录后重试。',
    )
    expect(templateLoadFailureText(new Error('登录已过期或未登录，请重新登录后重试。'))).toBe(
      '加载模板失败：登录状态已失效，请重新登录后重试。',
    )
    expect(templateLoadFailureText(new Error('HTTP 403 forbidden'))).toContain('没有权限')
    const notFound = templateLoadFailureText(new Error('HTTP 404 not found'))
    expect(notFound).toContain('网关')
    expect(notFound).toContain('过旧')
    expect(templateLoadFailureText(new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(templateLoadFailureText(undefined)).toBe('加载模板失败：操作失败，请稍后重试。')
    expect(templateLoadFailureText(new Error('boom'))).toBe('加载模板失败：boom')
  })
})
