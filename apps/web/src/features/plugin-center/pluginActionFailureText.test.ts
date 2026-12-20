import { describe, expect, it } from 'bun:test'
import { pluginActionFailureText } from './pluginActionFailureText'

describe('pluginActionFailureText', () => {
  const cases: { action: 'install' | 'update' | 'remove'; raw: string; want: string[] }[] = [
    { action: 'install', raw: 'HTTP 404', want: ['商店里没有这个插件', '刷新商店'] },
    { action: 'install', raw: 'HTTP 409', want: ['已经在当前助手安装', '更新'] },
    { action: 'update', raw: 'HTTP 401', want: ['登录状态已失效', '重新登录'] },
    { action: 'remove', raw: 'HTTP 403', want: ['没有权限', '管理员'] },
    { action: 'update', raw: 'fatal: unable to access https://example/repo: Could not resolve host', want: ['拉取插件仓库失败', '网络'] },
    { action: 'install', raw: 'HTTP 503', want: ['网关暂时不可用', '稍后重试'] },
    { action: 'remove', raw: 'disk full', want: ['删除插件失败', '磁盘'] },
  ]

  it('maps install/update/remove failures to Chinese cause plus next step', () => {
    for (const c of cases) {
      const text = pluginActionFailureText(c.action, new Error(c.raw))
      expect(text).toContain(c.want[0])
      expect(text).toContain(c.want[1])
    }
  })

  it('keeps the action name and original reason for unknown errors', () => {
    const text = pluginActionFailureText('install', new Error('boom'))
    expect(text).toContain('安装插件失败')
    expect(text).toContain('boom')
    expect(text).toContain('重试')
  })

  it('handles empty error values without printing undefined', () => {
    const text = pluginActionFailureText('update', '')
    expect(text).toContain('更新插件失败')
    expect(text).toContain('未知错误')
    expect(text).not.toContain('undefined')
  })
})
