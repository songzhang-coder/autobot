/**
 * 用户气泡 @workspace 媒体预览读取失败的中文指引。
 * 预览失败后会回退成文件卡片，但需要明确告诉用户原因和下一步，避免静默降级。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function workspaceMentionMediaFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) {
    return '预览加载失败：未知错误；请刷新会话后重试，也可直接使用下方文件卡片或让发送方重新发送。'
  }
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return '预览加载失败：登录状态已失效，请重新登录后重试。'
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return '预览加载失败：当前账号没有该工作区文件的权限，请确认工作区权限或让发送方重新发送。'
  }
  if (/404|not found|no such file|不存在/i.test(raw)) {
    return '预览加载失败：文件可能已被移动或删除，请刷新会话后重试，或让发送方重新发送附件。'
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return '预览加载失败：请求过于频繁；请稍等约 1 分钟后重试。'
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return '预览加载失败：请求超时；请检查网络后重试。'
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return '预览加载失败：网络不可达；请确认网关与网络状态后重试。'
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return '预览加载失败：服务暂时不可用；请稍后重试。'
  }
  return `预览加载失败：${raw}；请刷新会话后重试，也可直接使用下方文件卡片或让发送方重新发送。`
}
