import { describe, expect, it } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

const dir = import.meta.dir
const read = (name: string) => readFileSync(join(dir, name), 'utf8')

// P40-B：助手设置弹窗（984 行）把「channel / wake 插槽多选」两段几乎相同的 JSX 内联在里面。
// 抽成 HostBotSlotSection 后弹窗只保留两次调用；这里同时守住文案与选择行为留在新组件里。
describe('bot settings slot sections extraction', () => {
  it('keeps channel/wake copy and empty-state guidance in HostBotSlotSection', () => {
    const src = read('HostBotSlotSection.tsx')
    expect(src).toContain('暂无 channel 插槽')
    expect(src).toContain('暂无 wake 插槽')
    expect(src).toContain('同一插槽可被多个助手同时绑定')
    expect(src).toContain('hostBotEdit')
    expect(src).toContain('kind')
  })

  it('delegates both sections from the settings modal', () => {
    const modal = read('HostBotSettingsModal.tsx')
    expect(modal).toContain("from './HostBotSlotSection'")
    const calls = modal.match(/<HostBotSlotSection/g) || []
    expect(calls.length).toBe(2)
    expect(modal).not.toContain('暂无 channel 插槽')
    expect(modal).not.toContain('暂无 wake 插槽')
  })
})
