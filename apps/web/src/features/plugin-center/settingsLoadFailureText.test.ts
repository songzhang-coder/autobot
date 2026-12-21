import { describe, expect, it } from 'bun:test'
import { settingsLoadFailureText } from './pluginFailureText'

// P78-A：插件设置页加载失败过去只说「加载失败：<原始英文>」，
// 用户看不出是登录过期、插件没启用、动作没配置还是网关断了。
// 这里按错误特征给出中文原因 + 下一步，并保留原文兜底。
describe('settingsLoadFailureText', () => {
  it('explains login expiry and asks the user to sign in again', () => {
    const text = settingsLoadFailureText(new Error('HTTP 401 unauthorized'))
    expect(text).toContain('插件设置加载失败')
    expect(text).toContain('登录状态已失效')
    expect(text).toContain('重新登录')
  })

  it('explains missing permission without blaming the network', () => {
    const text = settingsLoadFailureText(new Error('forbidden: plugin not allowed for this account'))
    expect(text).toContain('没有权限')
    expect(text).toContain('管理员')
  })

  it('explains a disabled or unconfigured plugin action', () => {
    const text = settingsLoadFailureText(
      new Error('plugin action runtime is not configured'),
    )
    expect(text).toContain('动作未执行')
    expect(text).toContain('插件是否已启用')
  })

  it('explains a missing plugin and points at the plugin store', () => {
    const text = settingsLoadFailureText(new Error('plugin not found: office'))
    expect(text).toContain('插件不存在')
    expect(text).toContain('商店')
  })

  it('explains network failures and points at the gateway', () => {
    const text = settingsLoadFailureText(new Error('TypeError: Failed to fetch'))
    expect(text).toContain('无法连接网关')
    expect(text).toContain('网关进程')
  })

  it('falls back to the raw message and keeps the retry action', () => {
    const text = settingsLoadFailureText(new Error('boom'))
    expect(text).toContain('插件设置加载失败')
    expect(text).toContain('boom')
    expect(text).toContain('重试加载')
  })
})
