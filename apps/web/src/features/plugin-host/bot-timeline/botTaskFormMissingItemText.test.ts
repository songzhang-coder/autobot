import { describe, expect, test } from 'bun:test'
import { botTaskFormMissingItemText } from './botTaskFormMissingItemText'

// P82-A1：待决策表单缺少事项 id 时必须给出「原因 + 下一步」，
// 而不是只说「缺少待决策事项 id，无法提交」让用户卡在原地。
describe('botTaskFormMissingItemText', () => {
  test('说明原因', () => {
    const text = botTaskFormMissingItemText()
    expect(text).toContain('缺少 id')
    expect(text).toContain('无法提交')
  })

  test('给出可执行的下一步', () => {
    const text = botTaskFormMissingItemText()
    expect(text).toContain('重新打开')
    expect(text).toContain('刷新页面')
  })
})
