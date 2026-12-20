/**
 * 岗位时间线（bot rail）首屏加载失败的中文原因与下一步。
 *
 * 过去 `useBotRail` 直接把后端英文原文塞进空态，用户看不出是登录过期、会话已归档
 * 还是网关不可达，也不知道能不能重试。这里按错误特征给出原因与下一步，并保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function botRailLoadErrorText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '加载岗位时间线失败：'
  if (!raw) return `${prefix}未知错误；请稍后重试或刷新页面。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后再打开该会话。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有查看该会话时间线的权限，请确认会话归属。`
  }
  if (/404|not found|no such|不存在|已归档|已删除/i.test(raw)) {
    return `${prefix}会话不存在或已被归档，请从左侧重新选择会话或刷新页面。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}请求过于频繁，请稍等片刻后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${prefix}请求超时，请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}网络不可达，请确认网关与网络状态后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用，请稍后重试。`
  }
  return `${prefix}${raw}；请稍后重试，若持续失败请刷新页面后查看网关日志。`
}
