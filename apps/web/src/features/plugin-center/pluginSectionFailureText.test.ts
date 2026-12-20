import { describe, expect, it } from 'bun:test'
import { pluginSectionFailureText } from './pluginSectionFailureText'

describe('pluginSectionFailureText', () => {
  it('explains login/permission failures when loading bot plugin settings', () => {
    const unauth = pluginSectionFailureText('load', new Error('HTTP 401 Unauthorized'))
    expect(unauth).toContain('加载插件设置失败')
    expect(unauth).toContain('重新登录')
    const forbidden = pluginSectionFailureText('load', new Error('HTTP 403 Forbidden'))
    expect(forbidden).toContain('没有权限')
    expect(forbidden).toContain('维护者')
  })

  it('points at refresh when a plugin or repository is missing or archived', () => {
    const notFound = pluginSectionFailureText('delist', new Error('HTTP 404 not found'))
    expect(notFound).toContain('下架插件失败')
    expect(notFound).toContain('刷新列表')
    const archived = pluginSectionFailureText('delist', new Error('repository is already archived (409)'))
    expect(archived).toContain('已归档')
    expect(archived).toContain('刷新列表')
  })

  it('distinguishes network and server failures with next steps', () => {
    const network = pluginSectionFailureText('load', new Error('Failed to fetch'))
    expect(network).toContain('无法连接')
    expect(network).toContain('重试')
    const server = pluginSectionFailureText('load', new Error('HTTP 502 Bad Gateway'))
    expect(server).toContain('服务暂时不可用')
    expect(server).toContain('稍后重试')
  })

  it('keeps the raw detail and gives a safe fallback for unknown errors', () => {
    expect(pluginSectionFailureText('delist', new Error('permission denied by git'))).toContain('permission denied by git')
    const fallback = pluginSectionFailureText('load', '')
    expect(fallback).toContain('未知错误')
    expect(fallback).toContain('稍后重试')
  })
})
