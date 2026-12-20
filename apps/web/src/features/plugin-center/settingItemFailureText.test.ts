import { describe, expect, it } from 'bun:test'
import { settingItemFailureText } from './settingItemFailureText'

// P63-A：助手设置项保存/动作/二维码轮询/助手列表加载失败过去直接展示英文原文；
// 这里按动作与错误特征给出中文原因 + 下一步，原始信息保留便于排查。
describe('settingItemFailureText', () => {
  it('keeps the action-specific prefix', () => {
    expect(settingItemFailureText('save', new Error('boom'))).toContain('保存设置失败')
    expect(settingItemFailureText('action', new Error('boom'))).toContain('执行操作失败')
    expect(settingItemFailureText('poll', new Error('boom'))).toContain('刷新二维码状态失败')
    expect(settingItemFailureText('loadBots', new Error('boom'))).toContain('加载助手列表失败')
  })

  it('asks for re-login or admin permission on auth failures', () => {
    const expired = settingItemFailureText('save', new Error('HTTP 401 unauthorized'))
    expect(expired).toContain('登录状态已失效')
    expect(expired).toContain('重新登录')
    const forbidden = settingItemFailureText('action', new Error('HTTP 403 forbidden'))
    expect(forbidden).toContain('没有权限')
    expect(forbidden).toContain('管理员')
  })

  it('explains missing field/plugin endpoints', () => {
    const text = settingItemFailureText('save', new Error('HTTP 404 not found'))
    expect(text).toContain('插件或设置项已不存在')
    expect(text).toContain('刷新')
  })

  it('gives retry guidance for throttling, network and server errors', () => {
    const throttled = settingItemFailureText('action', new Error('HTTP 429 too many requests'))
    expect(throttled).toContain('过于频繁')
    expect(throttled).toContain('重试')
    const offline = settingItemFailureText('save', new Error('Failed to fetch'))
    expect(offline).toContain('无法连接网关')
    expect(offline).toContain('网络可达')
    const server = settingItemFailureText('poll', new Error('HTTP 502 bad gateway'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('网关日志')
  })

  it('preserves the raw detail and never drops the failure', () => {
    const text = settingItemFailureText('action', new Error('permission denied on keyring'))
    expect(text).toContain('permission denied on keyring')
    expect(text).toContain('重试')
    const empty = settingItemFailureText('loadBots', '')
    expect(empty).toContain('未知错误')
    expect(empty).toContain('重试')
  })
})
