import { describe, expect, it } from 'bun:test'
import { pluginEventErrorText } from './pluginEventErrorText'

describe('pluginEventErrorText', () => {
  it('explains a missing session before the event is sent', () => {
    const text = pluginEventErrorText('desktop.open', new Error('当前没有会话'))
    expect(text).toContain('还没有会话')
    expect(text).toContain('创建会话')
    expect(text).not.toContain('Failed')
  })

  it('points at plugin center when no subscriber handles the event', () => {
    expect(pluginEventErrorText('file.open', '没有可以处理它的插件')).toContain('插件中心')
    expect(pluginEventErrorText('file.open', 'no plugin can handle it')).toContain('「file.open」')
    expect(pluginEventErrorText('file.open', 'noSubscriber')).toContain('安装或启用')
  })

  it('maps auth, permission and conflict failures to next steps', () => {
    expect(pluginEventErrorText('ask', 'unauthorized')).toContain('重新登录')
    expect(pluginEventErrorText('ask', new Error('403 forbidden'))).toContain('权限')
    expect(pluginEventErrorText('ask', '409 conflict')).toContain('稍等')
  })

  it('maps timeout, network and not-found failures', () => {
    expect(pluginEventErrorText('desktop.click', new Error('deadline exceeded'))).toContain('超时')
    expect(pluginEventErrorText('desktop.click', new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(pluginEventErrorText('desktop.click', 'Load failed')).toContain('确认网关在运行')
    expect(pluginEventErrorText('desktop.click', '404 not found')).toContain('插件中心')
  })

  it('keeps Chinese messages and annotates unknown ones', () => {
    expect(pluginEventErrorText('x', '参数无效')).toBe('参数无效')
    expect(pluginEventErrorText('x', 'odd thing')).toContain('odd thing')
    expect(pluginEventErrorText('x', 'odd thing')).toContain('网关日志')
    expect(pluginEventErrorText('', undefined)).toContain('网关日志')
  })
})
