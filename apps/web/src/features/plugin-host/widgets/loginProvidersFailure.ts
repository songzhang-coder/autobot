/**
 * 登录页「可用登录方式」请求失败时的中文提示。
 *
 * 过去 `fetchAuthProviders` 在请求失败时静默返回空数组，登录页据此展示
 * 「当前未配置任何登录方式」，把网络/网关故障误导成配置问题。
 * 这里把失败原因翻成可操作中文：只说加载失败与下一步，不冒充「未配置」。
 */

const NETWORK_HINTS = [
  'failed to fetch',
  'fetch failed',
  'load failed',
  'networkerror',
  'network request failed',
  'econnrefused',
  'enotfound',
]

const TIMEOUT_HINTS = ['timeout', 'timed out', '超时', 'deadline exceeded']

/** 失败原因 → 中文原因 + 下一步；请求成功（空串）返回空串，交给正常提示。 */
export function loginProvidersFailureText(raw: string): string {
  const message = String(raw || '').trim()
  if (!message) return ''
  const lower = message.toLowerCase()
  const next = '请刷新页面重试；若持续失败，请检查网关 /api/auth/providers 是否可访问（或联系管理员）。'
  if (TIMEOUT_HINTS.some((hint) => lower.includes(hint))) {
    return `登录方式加载超时：网关没有在预期时间内响应。${next}`
  }
  if (NETWORK_HINTS.some((hint) => lower.includes(hint))) {
    return `登录方式加载失败：无法连接网关（网络中断、网关未启动或地址不对）。${next}`
  }
  return `登录方式加载失败：${message}${next}`
}
