import { describe, expect, test } from 'bun:test'
import { pluginSessionEnvUnavailableText } from './pluginSessionEnvUnavailableText'

// P82-A2：插件要写会话环境、但当前不在聊天会话时，必须告诉用户怎么切回会话，
// 而不是只抛一句「当前不在聊天会话，无法写入会话环境」。
describe('pluginSessionEnvUnavailableText', () => {
  test('说明原因', () => {
    const text = pluginSessionEnvUnavailableText()
    expect(text).toContain('不在聊天会话')
    expect(text).toContain('无法写入会话环境')
  })

  test('给出可执行的下一步', () => {
    const text = pluginSessionEnvUnavailableText()
    expect(text).toContain('选择一个聊天会话')
    expect(text).toContain('重试')
  })
})
