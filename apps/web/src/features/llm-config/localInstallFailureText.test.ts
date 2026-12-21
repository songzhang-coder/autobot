import { describe, expect, it } from 'bun:test'
import { localInstallFailureText } from './localInstallFailureText'

// P88-A：首次使用引导里点「添加本机」失败时，过去直接把 userFacingError 原文塞进错误区，
// 用户看不出是登录过期、没有权限、网关版本旧、令牌失效还是网络问题，也不知道下一步做什么。
// 这里固定文案语义：中文原因 + 下一步（并保留原文便于排查）。
describe('localInstallFailureText（P88）', () => {
  it('登录失效时提示刷新并重新登录后再点「添加本机」', () => {
    const text = localInstallFailureText('HTTP 401 unauthorized')
    expect(text).toContain('获取本机安装命令失败')
    expect(text).toContain('重新登录')
    expect(text).toContain('添加本机')
  })

  it('无权限时提示确认账号角色或联系管理员', () => {
    const text = localInstallFailureText('HTTP 403 forbidden')
    expect(text).toContain('权限')
    expect(text).toContain('管理员')
  })

  it('404 时提示网关版本与页面不一致并刷新重试', () => {
    const text = localInstallFailureText('HTTP 404 not found')
    expect(text).toContain('网关')
    expect(text).toContain('刷新')
    expect(text).toContain('404')
  })

  it('本机 runtime 令牌缺失或无效时提示重新生成安装命令', () => {
    const missing = localInstallFailureText('runtime token required')
    expect(missing).toContain('令牌')
    expect(missing).toContain('添加本机')

    const invalid = localInstallFailureText('invalid runtime token')
    expect(invalid).toContain('令牌')
    expect(invalid).toContain('添加本机')
  })

  it('超时与网络不可达各自给出可执行提示', () => {
    const timeout = localInstallFailureText('request timeout after 15s')
    expect(timeout).toContain('超时')
    expect(timeout).toContain('重试')

    const network = localInstallFailureText(new TypeError('Failed to fetch'))
    expect(network).toContain('无法连接网关')
    expect(network).toContain('重试')
  })

  it('5xx 服务端异常提示稍后重试并查看网关日志', () => {
    const text = localInstallFailureText('HTTP 502 bad gateway')
    expect(text).toContain('服务暂时不可用')
    expect(text).toContain('重试')
    expect(text).toContain('网关日志')
  })

  it('未知错误保留原文兜底并给下一步', () => {
    const text = localInstallFailureText(new Error('boom'))
    expect(text).toContain('获取本机安装命令失败：boom')
    expect(text).toContain('重试')
    expect(text).not.toContain('undefined')
  })

  it('空错误不输出 undefined，并提示未知错误与重试', () => {
    const text = localInstallFailureText('')
    expect(text).toContain('未知错误')
    expect(text).toContain('重试')
    expect(text).not.toContain('undefined')
    expect(text).not.toContain('（）')
  })
})
