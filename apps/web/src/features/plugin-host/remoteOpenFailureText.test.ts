import { describe, expect, it } from 'bun:test'
import { remoteOpenFailureText } from './remoteOpenFailureText'

// P76-A：打开远控失败不再只把原始 error.message 拼在 toast 里（如
// “打开远控失败：TypeError: Failed to fetch”），而是给原因 + 下一步。
describe('remoteOpenFailureText', () => {
  it('tells the user to pick or add a work environment when the id is missing', () => {
    const text = remoteOpenFailureText(new Error('工作环境 id 为空'))
    expect(text).toContain('工作环境')
    expect(text).toContain('添加')
  })

  it('points at the remote plugin when the tab is not ready', () => {
    const text = remoteOpenFailureText(new Error('远控页签未就绪'))
    expect(text).toContain('远控')
    expect(text).toContain('插件')
    expect(text).toContain('重试')
  })

  it('explains missing or duplicated host entries as a plugin configuration problem', () => {
    const missing = remoteOpenFailureText(new Error('没有已安装插件声明宿主入口 hostEntry=remote'))
    expect(missing).toContain('插件')
    expect(missing).toContain('安装')
    const duplicated = remoteOpenFailureText(new Error('多个插件声明了宿主入口 hostEntry=remote：a:remote、b:remote'))
    expect(duplicated).toContain('多个')
    expect(duplicated).toContain('插件')
  })

  it('turns auth and network failures into a next step', () => {
    expect(remoteOpenFailureText(new Error('401 unauthorized'))).toContain('重新登录')
    const offline = remoteOpenFailureText(new TypeError('Failed to fetch'))
    expect(offline).toContain('网关')
    expect(offline).toContain('网络')
  })

  it('keeps the original reason as a fallback and still suggests a next step', () => {
    const text = remoteOpenFailureText(new Error('unexpected boom'))
    expect(text).toContain('unexpected boom')
    expect(text).toContain('重试')
  })
})
