import { describe, expect, it } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { TemplatePreviewPanel } from './TemplatePickerModal'
import type { BotTemplatePreview } from './botTemplatesApi'

const preview: BotTemplatePreview = {
  templateId: 'price-watch',
  name: '网页价格监测',
  firstPrompt: '你被「网页价格监测」的周期唤醒触发（cron 0 9,21 * * *）',
  wakeCron: [{ id: 'price-check', expr: '0 9,21 * * *', tz: 'Asia/Shanghai', text: '价格巡检' }],
  tools: [
    {
      name: 'exec',
      required: true,
      defaultEnabled: false,
      note: '默认关闭，需开启 tools.exec.enabled 并 allow curl',
      configHint: 'tools.exec.enabled=true, tools.exec.allow=["curl"]',
    },
  ],
  assistantOutput: '【价格巡检 · 示例】\n- 商品 A：199.00 元（示例）',
  mock: true,
  previewNote: '试运行预览，未调用模型：以下内容由模板确定性渲染（mock）。',
}

describe('TemplatePreviewPanel', () => {
  it('renders mock note, first prompt, tool declarations and mock output', () => {
    const html = renderToStaticMarkup(createElement(TemplatePreviewPanel, { preview }))
    expect(html).toContain('试运行预览，未调用模型')
    expect(html).toContain('首轮提示样例')
    expect(html).toContain('你被「网页价格监测」的周期唤醒触发')
    expect(html).toContain('工具权限声明')
    expect(html).toContain('exec：需要开启（默认关闭）')
    expect(html).toContain('mock 助手输出')
    expect(html).toContain('商品 A：199.00 元')
    expect(html).toContain('0 9,21 * * *')
  })
})
