import { describe, expect, test } from 'bun:test'
import { extractApiErrorText } from './ChatTranscriptParse'
import { llmApiErrorGuidanceText } from './llmApiErrorGuidance'

function apiError(message: string, status?: number) {
  const error = status == null ? { message } : { status, message }
  return { type: 'system', subtype: 'api_error', error }
}

describe('llmApiErrorGuidanceText', () => {
  test('鉴权失败（401/403）：指向部署配置检查密钥', () => {
    for (const status of [401, 403]) {
      const text = llmApiErrorGuidanceText('Incorrect API key provided', status)
      expect(text).toContain('LLM_')
      expect(text).toContain('LLM_API_KEY')
      expect(text).toContain('重试')
    }
  })

  test('限流（429 / rate limit）：提示稍后重试并降并发', () => {
    const text = llmApiErrorGuidanceText('Rate limit reached for requests', 429)
    expect(text).toContain('请求过于频繁')
    expect(text).toContain('稍后重试')
  })

  test('额度不足：提示补充额度或换服务商', () => {
    const text = llmApiErrorGuidanceText('You exceeded your current quota, please check your plan and billing details')
    expect(text).toContain('额度')
    expect(text).toContain('LLM_')
  })

  test('上下文超长：提示缩短消息或清理历史', () => {
    const text = llmApiErrorGuidanceText('This model maximum context length is 128000 tokens')
    expect(text).toContain('上下文')
    expect(text).toContain('缩短')
  })

  test('服务端 5xx / 超时：提示稍后重试并查看网关日志', () => {
    const text = llmApiErrorGuidanceText('upstream connect error or disconnect', 502)
    expect(text).toContain('服务暂时不可用')
    expect(text).toContain('网关日志')
  })

  test('未知英文错误也给出通用下一步；已是中文则不重复提示', () => {
    const generic = llmApiErrorGuidanceText('something unexpected happened', null)
    expect(generic).toContain('LLM_')
    expect(generic).toContain('重试')
    expect(llmApiErrorGuidanceText('模型服务调用失败：请检查配置', 500)).toBe('')
  })
})

describe('extractApiErrorText 接入中文指引', () => {
  test('api_error 气泡保留原始信息并追加中文下一步', () => {
    const text = extractApiErrorText(apiError('Incorrect API key provided', 401))
    expect(text.startsWith('HTTP 401: ')).toBe(true)
    expect(text).toContain('Incorrect API key provided')
    expect(text).toContain('LLM_')
  })

  test('非 api_error 消息不产生文案', () => {
    expect(extractApiErrorText({ type: 'system', subtype: 'other' })).toBe('')
    expect(extractApiErrorText(null)).toBe('')
  })
})
