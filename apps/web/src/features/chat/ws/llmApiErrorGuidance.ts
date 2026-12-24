/**
 * 模型服务报错的中文下一步（P85-A）。
 * 聊天里的 `api_error` 气泡过去只展示上游英文原文（如 `Incorrect API key provided`），
 * 用户看不出该改哪里；这里把常见错误映射成「原因 + 去哪改 + 怎么重试」，
 * 原文仍保留在气泡里，指引只作为后缀追加。
 */

/** 已是中文的文案不重复追加指引。 */
function hasCjk(text: string): boolean {
  return /[\u4e00-\u9fa5]/.test(text)
}

/**
 * 返回中文下一步（以「下一步：」开头）；空文案、已是中文时返回空串，调用方无需追加。
 * status 为上游 HTTP 状态码（可缺省），message 为已解析出的错误原文。
 */
export function llmApiErrorGuidanceText(message: unknown, status: number | null = null): string {
  const raw = typeof message === 'string' ? message.trim() : ''
  if (!raw || hasCjk(raw)) return ''
  const code = typeof status === 'number' && Number.isFinite(status) ? status : null
  const lower = raw.toLowerCase()

  if (
    code === 401 ||
    code === 403 ||
    /invalid api key|incorrect api key|invalid_api_key|unauthorized|authentication|api key/.test(lower)
  ) {
    return '下一步：请检查部署配置的模型服务商（LLM_BASE_URL / LLM_API_KEY）主机地址与密钥是否正确、是否已过期，调整后重启网关重试发送；若仍返回 401/403，请确认该密钥已开通对应模型的调用权限。'
  }
  if (/quota|billing|insufficient|balance|余额|额度/.test(lower)) {
    return '下一步：该服务商额度不足，请补充额度或账单，或改用部署配置的其他模型服务商（LLM_*）后重启网关重试。'
  }
  if (code === 429 || /rate limit|too many requests|请求过于频繁/.test(lower)) {
    return '下一步：请求过于频繁，请稍后重试并降低并发（少开并行会话），或改用部署配置的限额更高的模型服务商（LLM_*）。'
  }
  if (/context length|maximum context|too many tokens|token limit/.test(lower)) {
    return '下一步：本次会话上下文超出模型上限，请缩短消息或清理历史后重试，也可改用部署配置的上下文更大的模型（LLM_MODEL）。'
  }
  if (
    (code != null && code >= 500) ||
    /overloaded|service unavailable|bad gateway|upstream|timeout|timed out|连接失败/.test(lower)
  ) {
    return '下一步：模型服务暂时不可用，请稍后重试；若持续失败请查看网关日志并确认服务商地址可达。'
  }
  return '下一步：请检查部署配置的模型服务商（LLM_*）地址、密钥与额度后重试；若持续失败请查看网关日志。'
}
