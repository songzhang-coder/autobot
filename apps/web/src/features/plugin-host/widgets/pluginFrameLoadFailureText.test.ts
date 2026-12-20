import { describe, expect, it } from 'bun:test'
import { pluginFrameLoadFailureText } from './pluginFrameLoadFailureText'

describe('pluginFrameLoadFailureText', () => {
  it('explains auth and permission failures with a next step', () => {
    expect(pluginFrameLoadFailureText('401 unauthorized')).toContain('重新登录')
    expect(pluginFrameLoadFailureText(new Error('invalid token'))).toContain('登录')
    expect(pluginFrameLoadFailureText('403 forbidden')).toContain('权限')
  })

  it('explains missing entry, timeout, network and server failures', () => {
    expect(pluginFrameLoadFailureText('404 not found')).toContain('插件')
    expect(pluginFrameLoadFailureText(new Error('request timeout'))).toContain('超时')
    expect(pluginFrameLoadFailureText('Failed to fetch')).toContain('网关')
    expect(pluginFrameLoadFailureText('502 bad gateway')).toContain('服务暂时不可用')
  })

  it('keeps a labeled fallback with the raw detail and a retry hint', () => {
    expect(pluginFrameLoadFailureText('')).toContain('未知错误')
    const raw = pluginFrameLoadFailureText(new Error('boom detail'))
    expect(raw).toContain('插件页面加载失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('重试')
  })
})
