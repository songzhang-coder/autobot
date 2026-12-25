import { describe, expect, it } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import {
  BOT_SETTINGS_TAB_TYPE,
  BOT_SETTINGS_TAB_TYPE_ID,
  HostBotSettingsModal,
} from './HostBotSettingsModal'

const dir = import.meta.dir
const read = (name: string) => readFileSync(join(dir, name), 'utf8')

// P108-1：HostBotSettingsModal.tsx 645 行拆成薄壳 + useBotSettingsModal + HostBotModelSection + HostBotSettingsFooter。
// 守住导出不变、弹窗自身不直接调用 React hooks（避免 hook 顺序受提前 return 影响），以及接线仍在。
describe('HostBotSettingsModal split (P108-1)', () => {
  it('keeps the public exports and tab type', () => {
    expect(typeof HostBotSettingsModal).toBe('function')
    expect(BOT_SETTINGS_TAB_TYPE_ID).toBe('builtin:bot-settings')
    expect(BOT_SETTINGS_TAB_TYPE).toEqual({
      id: 'builtin:bot-settings',
      title: '助手设置',
      icon: 'hubot',
    })
    const modal = read('HostBotSettingsModal.tsx')
    expect(modal).toContain("export { HostBotAvatar } from './HostBotAvatar'")
    expect(modal).toContain("export type { HostBotModelOption, HostBotChannelSlotOption } from './botSettingsModalModel'")
    expect(modal).toContain("export type { HostBotWorkspaceOption } from './HostBotWorkspaceSection'")
    expect(modal).toContain('export type HostBotSettingsModalProps')
  })

  it('delegates state, model section and footer to extracted modules', () => {
    const modal = read('HostBotSettingsModal.tsx')
    expect(modal).toContain("from './useBotSettingsModal'")
    expect(modal).toContain("from './HostBotModelSection'")
    expect(modal).toContain("from './HostBotSettingsFooter'")
    expect(modal).toContain('<HostBotModelSection')
    expect(modal).toContain('<HostBotSettingsFooter')
    expect(modal.match(/<HostBotSlotSection/g)?.length).toBe(2)
    // 模型分区文案留在新组件里，弹窗不再内联
    const modelSection = read('HostBotModelSection.tsx')
    expect(modelSection).toContain('主模型插槽')
    expect(modelSection).toContain('长任务模型池')
    expect(modal).not.toContain('长任务模型池')
    // 弹窗保持薄壳（避免再次长回 645 行）
    expect(modal.split('\n').length).toBeLessThanOrEqual(450)
  })

  it('calls no React hooks directly in the modal component', () => {
    const modal = read('HostBotSettingsModal.tsx')
    expect(modal).not.toContain("from 'react'")
    expect(modal).not.toMatch(/\buse(State|Effect|Memo|Callback|Ref|Reducer|Context)\s*\(/)
    const hook = read('useBotSettingsModal.ts')
    // hook 文件自身不得在提前 return 之后调用 hook：只允许 effect 回调里出现 `if (...) return`
    expect(hook).toContain('useBotSettingsSearch(open)')
    expect(hook).toContain("setPluginRequestScope('', '')")
  })
})
