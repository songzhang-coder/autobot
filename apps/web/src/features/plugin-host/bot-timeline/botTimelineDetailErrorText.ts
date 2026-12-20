/**
 * 助手时间线里打开某条记录时的详情加载失败指引。
 *
 * 过去详情对话框直接把后端英文原文塞进空态，用户看不出是登录过期、条目已被清理
 * 还是网络问题，也不知道该关闭还是刷新。这里按错误特征给出原因与下一步，并保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function botTimelineDetailErrorText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '加载时间线条目详情失败：'
  if (!raw) return `${prefix}未知错误；请关闭后重试。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后重试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有查看该条目的权限，请确认会话归属。`
  }
  if (/404|not found|no such|不存在/i.test(raw)) {
    return `${prefix}条目可能已被归档或清理，请关闭对话框后刷新时间线。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}请求过于频繁，请稍等片刻再重试。`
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
  return `${prefix}${raw}；请关闭后重试，若持续失败请查看网关日志。`
}
