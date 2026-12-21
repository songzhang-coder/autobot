/**
 * 登录页错误的中文指引：把 /login?error=… 与桌面端 authMessage 里的原始英文/简短原因
 * 转成「原因 + 下一步」，保留原文兜底，避免用户只看到 `oidc token exchange failed` 这类英文。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

export function loginErrorText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return ''
  if (/取消|cancel|access_denied|denied|拒绝/i.test(raw)) {
    return '登录已取消或未获得授权；请重新点击登录，并在授权页点击「允许 / 同意」后返回。'
  }
  if (/过期|失效|invalid[_ ]?state|state mismatch|csrf|expired/i.test(raw)) {
    return '登录状态已过期或已失效；请关闭本页后重新点击「登录」再试。'
  }
  if (/换票|授权码|token|oidc|userinfo|subject|回调|callback/i.test(raw)) {
    return '登录失败：登录服务返回异常；请稍后重试，若持续失败请联系管理员检查 SSO / Google 登录配置。'
  }
  if (/Failed to fetch|network|timeout|超时|ECONNREFUSED|fetch failed|网络/i.test(raw)) {
    return '无法连接登录服务（网络异常或请求超时）；请检查网络连接并确认网关已启动后刷新本页重试。'
  }
  return `登录失败：${raw}；请重试，若仍失败请联系管理员查看网关日志。`
}
