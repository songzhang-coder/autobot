import { describe, expect, it } from 'bun:test'
import { pluginContributionsFailureText } from './pluginContributionsFailureText'

// P77-A：插件贡献（页签类型 / 宿主入口 / 设置项）刷新失败过去只在控制台
// console.warn，用户点「新增插件」看到的是「暂无可新增的插件」这类空态，
// 分不清是登录过期、没权限、网关太旧还是插件清单接口挂了。
describe('pluginContributionsFailureText', () => {
  it('asks for re-login when the session or token is gone', () => {
    const text = pluginContributionsFailureText(new Error('401 unauthorized'))
    expect(text).toContain('登录')
    expect(text).toContain('重新登录')
  })

  it('explains permission failures and points at the admin', () => {
    const text = pluginContributionsFailureText(new Error('403 forbidden: plugin contributions denied'))
    expect(text).toContain('权限')
    expect(text).toContain('管理员')
  })

  it('tells the user to upgrade an old gateway when the endpoint is missing', () => {
    const text = pluginContributionsFailureText(new Error('404 not found /api/plugins/contributions'))
    expect(text).toContain('网关')
    expect(text).toContain('版本')
  })

  it('gives network, timeout and 5xx their own next steps', () => {
    expect(pluginContributionsFailureText(new TypeError('Failed to fetch'))).toContain('网络')
    expect(pluginContributionsFailureText(new Error('request timeout after 10s'))).toContain('超时')
    expect(pluginContributionsFailureText(new Error('502 bad gateway'))).toContain('暂时不可用')
  })

  it('keeps the raw reason as a fallback and still suggests retrying', () => {
    const text = pluginContributionsFailureText(new Error('unexpected boom'))
    expect(text).toContain('unexpected boom')
    expect(text).toContain('重试')
    expect(pluginContributionsFailureText(undefined)).toContain('未知错误')
  })
})
