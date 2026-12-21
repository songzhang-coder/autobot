import { describe, expect, it } from 'bun:test'
import { humanizeSessionError } from './sessionErrorText'

describe('humanizeSessionError', () => {
  it('maps turn.terminal reason codes to actionable Chinese copy', () => {
    expect(humanizeSessionError('model_error')).toBe(
      '模型调用失败，请检查模型服务商配置与网络连通性后重试',
    )
    expect(humanizeSessionError('empty_output')).toBe('模型没有返回内容，请重试或换一个模型')
    expect(humanizeSessionError('prompt_too_long')).toBe(
      '上下文过长，请压缩会话或缩短输入后再试',
    )
    expect(humanizeSessionError('rate_limited')).toBe('模型请求过于频繁，请稍后再试')
  })

    it('本地化未识别的英文运行期错误，并保留中文 resultText 原文', () => {
    // P92-A：连接被拒绝曾原样回显裸英文，现在给中文原因 + 下一步。
    const result =
      'Post "http://127.0.0.1:9/v1/chat/completions": dial tcp 127.0.0.1:9: connect: connection refused'
    const text = humanizeSessionError(result)
    expect(text).toContain('无法连接模型服务或网关')
    expect(text).toContain('重新发送')
    expect(humanizeSessionError('模型返回内容为空，请重试')).toBe('模型返回内容为空，请重试')
  })

  it('only humanizes the first line when firstLineOnly is set', () => {
    expect(humanizeSessionError('model_error\nsecond line', true)).toBe(
      '模型调用失败，请检查模型服务商配置与网络连通性后重试',
    )
    expect(humanizeSessionError('model_error\nsecond line')).toBe(
      '模型调用失败，请检查模型服务商配置与网络连通性后重试\nsecond line',
    )
  })
})
