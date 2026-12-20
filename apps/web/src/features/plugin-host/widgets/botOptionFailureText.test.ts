import { describe, expect, it } from 'bun:test'
import { botOptionFailureText } from './botOptionFailureText'

describe('botOptionFailureText', () => {
  it('keeps the list-specific prefix and explains auth failures', () => {
    expect(botOptionFailureText('workspace', new Error('401 unauthorized'))).toContain('工作环境')
    expect(botOptionFailureText('workspace', new Error('401 unauthorized'))).toContain('重新登录')
    expect(botOptionFailureText('channel', new Error('invalid token'))).toContain('channel 插槽')
    expect(botOptionFailureText('wake', new Error('登录已过期'))).toContain('重新登录')
  })

  it('guides permission, missing endpoint and rate limit cases', () => {
    expect(botOptionFailureText('bots', new Error('403 forbidden'))).toContain('权限')
    expect(botOptionFailureText('channel', new Error('404 not found'))).toContain('网关可能过旧')
    expect(botOptionFailureText('wake', new Error('429 too many requests'))).toContain('稍等')
  })

  it('explains network, timeout and server failures', () => {
    expect(botOptionFailureText('workspace', new Error('ECONNREFUSED'))).toContain('网络不可达')
    expect(botOptionFailureText('bots', new Error('request timeout'))).toContain('请求超时')
    expect(botOptionFailureText('channel', new Error('502 bad gateway'))).toContain('服务暂时不可用')
  })

  it('turns the two known model list states into default-model guidance', () => {
    const missing = botOptionFailureText('model', new Error('插件未安装: llm'))
    expect(missing).toContain('LLM_*')
    expect(missing).toContain('默认模型')
    expect(missing).not.toBe('插件未安装: llm')
    const noSession = botOptionFailureText('model', new Error('无会话的动作调用须指定终端'))
    expect(noSession).toContain('LLM_*')
    expect(noSession).not.toContain('终端')
  })

  it('falls back to a labeled message and preserves the raw detail', () => {
    expect(botOptionFailureText('model', '')).toContain('未知错误')
    const raw = botOptionFailureText('workspace', new Error('boom detail'))
    expect(raw).toContain('工作环境')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('网关日志')
  })
})
