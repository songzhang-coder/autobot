import { describe, expect, it } from 'bun:test'
import { workbenchFileOpenFailureText } from './workbenchFileOpenFailureText'

describe('workbenchFileOpenFailureText', () => {
  it('explains auth and permission failures for opening files', () => {
    expect(workbenchFileOpenFailureText('open', new Error('401 unauthorized'))).toContain('重新登录')
    expect(workbenchFileOpenFailureText('open', '403 forbidden')).toContain('权限')
  })

  it('explains missing files, timeout, network and server failures', () => {
    const missing = workbenchFileOpenFailureText('open', new Error('文件不存在: /tmp/a.ts'))
    expect(missing).toContain('文件不存在')
    expect(missing).toContain('刷新')
    const folder = workbenchFileOpenFailureText('reveal', new Error('目录不存在'))
    expect(folder).toContain('定位目录失败')
    expect(workbenchFileOpenFailureText('open', new Error('request timeout'))).toContain('超时')
    expect(workbenchFileOpenFailureText('reveal', 'Failed to fetch')).toContain('网关')
    expect(workbenchFileOpenFailureText('open', '503 service unavailable')).toContain('服务暂时不可用')
  })

  it('keeps a labeled fallback with the raw detail and a retry hint', () => {
    expect(workbenchFileOpenFailureText('open', '')).toContain('未知错误')
    const raw = workbenchFileOpenFailureText('reveal', new Error('boom detail'))
    expect(raw).toContain('定位目录失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('重试')
  })
})
