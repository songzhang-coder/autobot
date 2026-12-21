import { describe, expect, it } from 'bun:test'
import { workspaceMentionMediaFailureText } from './workspaceMentionMediaFailureText'

// P90-A：聊天气泡里的 @workspace 图片/视频/音频预览读取失败时，过去静默回退成文件卡片，
// 用户不知道是文件被移动、登录失效还是网络问题，也不知道下一步怎么做。
describe('workspaceMentionMediaFailureText（P90）', () => {
  it('文件不存在时提示刷新会话或让发送方重发', () => {
    const text = workspaceMentionMediaFailureText('read blob 404 not found')
    expect(text).toContain('预览加载失败')
    expect(text).toContain('移动或删除')
    expect(text).toContain('刷新会话')
    expect(text).toContain('重新发送')
  })

  it('登录失效时提示重新登录后重试', () => {
    const text = workspaceMentionMediaFailureText('HTTP 401 unauthorized')
    expect(text).toContain('预览加载失败')
    expect(text).toContain('重新登录')
    expect(text).toContain('重试')
  })

  it('无权限时提示确认工作区权限', () => {
    const text = workspaceMentionMediaFailureText('403 forbidden')
    expect(text).toContain('预览加载失败')
    expect(text).toContain('权限')
  })

  it('超时与网络不可达给出可执行提示', () => {
    const timeout = workspaceMentionMediaFailureText(new Error('request timeout'))
    expect(timeout).toContain('超时')
    expect(timeout).toContain('重试')

    const network = workspaceMentionMediaFailureText(new TypeError('Failed to fetch'))
    expect(network).toContain('网络')
    expect(network).toContain('重试')
  })

  it('服务不可用时提示稍后重试', () => {
    const text = workspaceMentionMediaFailureText('HTTP 503 service unavailable')
    expect(text).toContain('服务暂时不可用')
    expect(text).toContain('重试')
  })

  it('未知错误保留原因并给出下载或重发建议', () => {
    const text = workspaceMentionMediaFailureText('blob decode failed')
    expect(text).toContain('blob decode failed')
    expect(text).toContain('刷新会话')
    expect(text).toContain('文件卡片')
  })

  it('空错误也输出中文下一步', () => {
    const text = workspaceMentionMediaFailureText('')
    expect(text).toContain('预览加载失败')
    expect(text).toContain('刷新会话')
  })
})
