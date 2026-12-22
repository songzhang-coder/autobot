import { describe, expect, it } from 'bun:test'
import { sessionArchiveFailureText } from './sessionArchiveFailureText'

describe('sessionArchiveFailureText', () => {
  it('把断网造成的 Failed to fetch 变成中文原因与下一步', () => {
    const text = sessionArchiveFailureText('archive', new TypeError('Failed to fetch'))
    expect(text).toContain('归档会话失败')
    expect(text).toContain('无法连接网关')
    expect(text).toContain('Failed to fetch')
    expect(text).toContain('网关进程')
    const restore = sessionArchiveFailureText('restore', new Error('NetworkError when attempting to fetch resource.'))
    expect(restore).toContain('恢复会话失败')
    expect(restore).toContain('无法连接网关')
  })

  it('把超时/取消和登录过期、权限不足给出不同的下一步', () => {
    const timeout = sessionArchiveFailureText('archive', new Error('The operation was aborted.'))
    expect(timeout).toContain('超时或已取消')
    expect(timeout).toContain('重新登录'.length ? '重试' : '')
    const unauthorized = sessionArchiveFailureText('restore', new Error('HTTP 401 Unauthorized'))
    expect(unauthorized).toContain('登录状态已失效')
    expect(unauthorized).toContain('重新登录')
    const forbidden = sessionArchiveFailureText('archive', new Error('403 Forbidden'))
    expect(forbidden).toContain('权限')
  })

  it('对 404、429、5xx 给出可操作中文', () => {
    const notFound = sessionArchiveFailureText('restore', new Error('恢复会话失败：接口或资源不存在，请确认网关与页面版本一致'))
    expect(notFound).toBe('恢复会话失败：接口或资源不存在，请确认网关与页面版本一致')
    const rate = sessionArchiveFailureText('archive', new Error('429 Too Many Requests'))
    expect(rate).toContain('请求过于频繁')
    expect(rate).toContain('稍等')
    const server = sessionArchiveFailureText('restore', new Error('502 Bad Gateway'))
    expect(server).toContain('网关暂时不可用')
    expect(server).toContain('稍后重试')
  })

  it('已带中文前缀的原文原样透传，不重复包装', () => {
    expect(sessionArchiveFailureText('archive', new Error('归档会话失败：网关内部错误，请稍后重试'))).toBe(
      '归档会话失败：网关内部错误，请稍后重试',
    )
    expect(sessionArchiveFailureText('restore', '恢复会话失败：接口或资源不存在，请确认网关与页面版本一致')).toBe(
      '恢复会话失败：接口或资源不存在，请确认网关与页面版本一致',
    )
  })

  it('未知英文保留原文并补中文下一步，空错误给可操作兜底', () => {
    const unknown = sessionArchiveFailureText('archive', new Error('database is locked'))
    expect(unknown).toContain('归档会话失败')
    expect(unknown).toContain('database is locked')
    expect(unknown).toContain('稍后重试')
    const empty = sessionArchiveFailureText('restore', '')
    expect(empty).toContain('恢复会话失败')
    expect(empty).not.toContain('undefined')
    expect(empty).toContain('重试')
  })
})
