import { describe, expect, it } from 'bun:test'
import {
  pluginSessionEnvWriteFailureText,
  sessionEnvLoadFailureText,
} from './sessionEnvFailureText'

/**
 * P72-A：会话环境（/api/sessions/overrides）读写失败的中文指引。
 * 过去「加载会话环境失败」「插件写会话环境失败」直接拼 errorText(error)：
 * 断网时显示 `TypeError: Failed to fetch`，插件越权/键归属错误时只显示原始校验文案。
 */
describe('sessionEnvLoadFailureText', () => {
  it('turns network failures into actionable Chinese guidance', () => {
    const text = sessionEnvLoadFailureText(new TypeError('Failed to fetch'))
    expect(text).toContain('加载会话环境失败')
    expect(text).toContain('无法连接网关')
    expect(text).not.toContain('Failed to fetch')
    expect(text).not.toContain('TypeError')
  })

  it('distinguishes auth, permission and missing session', () => {
    expect(
      sessionEnvLoadFailureText(new Error('登录已过期或未登录，请重新登录后重试。')),
    ).toContain('重新登录')
    expect(
      sessionEnvLoadFailureText(new Error('当前账号没有权限执行该操作，请确认登录账号或联系管理员。')),
    ).toContain('权限')
    expect(
      sessionEnvLoadFailureText(new Error('会话不存在，或不属于当前登录账号；请刷新页面后重试。')),
    ).toContain('重新选择会话')
  })

  it('handles gateway/terminal errors and empty values', () => {
    expect(sessionEnvLoadFailureText(new Error('会话终端不可用: 设备离线'))).toContain('暂时不可用')
    expect(sessionEnvLoadFailureText(undefined)).toContain('未知错误')
    expect(sessionEnvLoadFailureText('')).toContain('未知错误')
  })
})

describe('pluginSessionEnvWriteFailureText', () => {
  it('surfaces plugin ownership rejection as permission guidance', () => {
    const text = pluginSessionEnvWriteFailureText(
      'desk',
      new Error('环境变量 WS_AGENT_MODE 只能由用户设置'),
    )
    expect(text).toContain('插件 desk 写会话环境失败')
    expect(text).toContain('无权写入')
    expect(text).toContain('env.schema')
  })

  it('handles missing session, offline terminal, expired login and network failures', () => {
    expect(
      pluginSessionEnvWriteFailureText('desk', new Error('会话不存在，或不属于当前登录账号')),
    ).toContain('重新选择会话')
    expect(
      pluginSessionEnvWriteFailureText('desk', new Error('会话终端不可用: device offline')),
    ).toContain('工作环境在线')
    expect(
      pluginSessionEnvWriteFailureText('desk', new Error('登录令牌无效或已过期，请重新登录后重试。')),
    ).toContain('重新登录')
    const net = pluginSessionEnvWriteFailureText('desk', new TypeError('Failed to fetch'))
    expect(net).toContain('无法连接网关')
    expect(net).not.toContain('Failed to fetch')
  })

  it('falls back to caller name and raw message', () => {
    expect(pluginSessionEnvWriteFailureText('', new Error('boom'))).toBe(
      '插件写会话环境失败：boom；请重试，若持续失败请刷新页面并查看网关日志。',
    )
    expect(pluginSessionEnvWriteFailureText('desk', undefined)).toContain('未知错误')
  })
})
