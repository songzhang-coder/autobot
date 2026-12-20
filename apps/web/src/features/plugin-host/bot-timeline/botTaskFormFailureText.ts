/**
 * 助手提问表单（decide 问答）提交失败指引。
 *
 * 过去提交/跳过失败只把后端原始错误显示在表单下方，用户不知道是登录过期、提问已过期
 * 还是网络抖动，也不知道还能不能再次提交。这里按错误特征给出原因与下一步，并保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function botTaskFormFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '提交回答失败：'
  if (!raw) return `${prefix}未知错误；请再次点击「提交」，或点击「跳过」由助手继续。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后再打开该提问。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有该会话的操作权限，请确认会话归属后重试。`
  }
  if (/404|not found|no such|session .*not found|会话.*不存在/i.test(raw)) {
    return `${prefix}会话或提问已不存在，请关闭此面板并重新打开会话。`
  }
  if (/409|conflict|already answered|已过期|expired/i.test(raw)) {
    return `${prefix}该提问已被回答或已过期，请刷新会话查看最新状态。`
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
  return `${prefix}${raw}；可再次点击「提交」，或点击「跳过」由助手继续。`
}
