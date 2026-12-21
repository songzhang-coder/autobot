import { describe, expect, it } from 'bun:test'
import { runnerFailureText } from './runnerFailureText'

describe('runnerFailureText', () => {
  it('本地化连接类英文错误并给出下一步', () => {
    const text = runnerFailureText(
      'Post "http://127.0.0.1:9/v1/chat/completions": dial tcp 127.0.0.1:9: connect: connection refused',
    )
    expect(text).toContain('会话执行失败：')
    expect(text).toContain('无法连接模型服务或网关')
    expect(text).toContain('重新发送')
  })

  it('本地化超时、限流、服务端错误、权限', () => {
    expect(runnerFailureText('context deadline exceeded')).toContain('请求超时')
    expect(runnerFailureText('429 Too Many Requests')).toContain('被限流')
    expect(runnerFailureText('502 Bad Gateway')).toContain('网关暂时不可用')
    expect(runnerFailureText('permission denied')).toContain('权限不足')
  })

  it('英文原文兜底仍带中文原因与下一步', () => {
    const text = runnerFailureText('some vendor specific failure code 0x5')
    expect(text.startsWith('会话执行失败：')).toBe(true)
    expect(text).toContain('some vendor specific failure code 0x5')
    expect(text).toContain('若持续失败请刷新页面或查看网关日志')
    // 回归：boom/room 这类含 OOM 子串的词不要被误判成内存不足。
    expect(runnerFailureText('boom')).toContain('会话执行失败：boom')
  })

  it('已是中文的原文不重复包装', () => {
    expect(runnerFailureText('模型返回内容为空，请重试')).toBe('模型返回内容为空，请重试')
  })

  it('空错误给可操作兜底', () => {
    const text = runnerFailureText('')
    expect(text).toContain('没有拿到具体错误')
    expect(text).toContain('重新发送')
    expect(runnerFailureText(null)).toBe(text)
  })
})
