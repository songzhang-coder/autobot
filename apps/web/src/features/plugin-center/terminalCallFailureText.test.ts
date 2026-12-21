import { describe, expect, it } from 'bun:test'
import { terminalCallFailureText } from './terminalCallFailureText'

// P87-A：「本地」插件卡片的终端级调用失败时，过去直接把服务端 call.error 原文塞进详情列，
// 用户看不出是终端离线、插件已卸载还是权限问题，也不知道下一步。这里固定文案语义。
describe('terminalCallFailureText（P87）', () => {
  it('登录过期时提示重新登录', () => {
    const text = terminalCallFailureText('HTTP 401 unauthorized')
    expect(text).toContain('终端调用失败')
    expect(text).toContain('重新登录')
  })

  it('无权限时提示确认账号角色或插件归属', () => {
    const text = terminalCallFailureText('403 forbidden')
    expect(text).toContain('权限')
    expect(text).toContain('管理员')
  })

  it('插件或终端不存在时提示确认安装并刷新', () => {
    const text = terminalCallFailureText('plugin not found')
    expect(text).toContain('已安装')
    expect(text).toContain('刷新')
  })

  it('终端离线与超时各自给出可执行提示（不被 404 分支抢走）', () => {
    const offline = terminalCallFailureText('terminal offline')
    expect(offline).toContain('终端不在线')
    expect(offline).toContain('工作环境')

    const timeout = terminalCallFailureText('context deadline exceeded: timeout')
    expect(timeout).toContain('超时')
    expect(timeout).toContain('重试')
  })

  it('限流与网络不可达分支', () => {
    expect(terminalCallFailureText('429 too many requests')).toContain('稍等')
    expect(terminalCallFailureText('Failed to fetch')).toContain('网络')
  })

  it('5xx 服务端异常提示稍后重试', () => {
    const text = terminalCallFailureText('502 bad gateway')
    expect(text).toContain('稍后重试')
    expect(text).toContain('502')
  })

  it('未知错误保留原文兜底并给下一步', () => {
    const text = terminalCallFailureText(new Error('boom'))
    expect(text).toContain('终端调用失败：boom')
    expect(text).toContain('稍后重试')
    expect(text).not.toContain('undefined')
  })

  it('空错误不输出 undefined 噪声', () => {
    const text = terminalCallFailureText('')
    expect(text).toContain('未知错误')
    expect(text).toContain('刷新')
    expect(text).not.toContain('undefined')
  })
})
