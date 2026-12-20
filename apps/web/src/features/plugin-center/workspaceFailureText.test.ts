import { describe, expect, it } from 'bun:test'
import { workspaceFailureText } from './workspaceFailureText'

// P53-A：远控设置里的「打开远控/启用桌面/更新 runtime/解绑/改名/添加本机」失败时
// 过去直接把后端原文（可能是英文或裸 HTTP 码）弹给用户，缺少下一步。这里固定文案语义。
describe('workspaceFailureText', () => {
  it('explains offline devices and stale device records', () => {
    const offline = workspaceFailureText('打开远控', new Error('device offline'))
    expect(offline).toContain('打开远控失败')
    expect(offline).toContain('离线')
    expect(offline).toContain('上线')

    const gone = workspaceFailureText('更新 runtime', new Error('runtime device not found'))
    expect(gone).toContain('更新 runtime失败')
    expect(gone).toContain('不在当前账号下')
    expect(gone).toContain('刷新')
  })

  it('maps auth, permission and network failures to next steps', () => {
    expect(workspaceFailureText('添加本机', new Error('HTTP 401'))).toContain('重新登录')
    expect(workspaceFailureText('解绑', new Error('HTTP 403'))).toContain('权限')
    expect(workspaceFailureText('改名', new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(workspaceFailureText('添加云桌面', new Error('boom'))).toContain('boom')
    expect(workspaceFailureText('添加云桌面', new Error('boom'))).toContain('稍后重试')
    expect(workspaceFailureText('打开远控', '')).toContain('未知错误')
  })
})
