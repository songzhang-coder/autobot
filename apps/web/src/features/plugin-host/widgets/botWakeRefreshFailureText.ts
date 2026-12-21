/**
 * 打开「下次醒来」面板时刷新助手信息的失败提示（P81-A1）。
 *
 * 过去 `useHostBotsState.onToggleWake` 的 `fetchBot` 失败被 `.catch(() => undefined)`
 * 静默吞掉：面板仍显示陈旧的唤醒时间/周期，用户不知道刷新失败、也没有下一步。
 * 这里按错误特征给出中文原因 + 下一步，保留原始信息便于排查。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function botWakeRefreshFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '刷新唤醒信息失败：'
  if (!raw) return `${prefix}未知错误；请关闭面板后重试，或刷新页面。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后再打开「下次醒来」。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有查看该助手的权限，请确认助手归属后重试。`
  }
  if (/404|not found|no such|不存在|已删除/i.test(raw)) {
    return `${prefix}该助手可能已被删除，请刷新助手列表后重新选择。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}请求过于频繁，请稍等片刻后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${prefix}请求超时，请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}无法连接网关，请确认网关与网络状态后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用，请稍后重试；若持续失败请查看网关日志。`
  }
  return `${prefix}${raw}；请关闭面板后重试，若持续失败请查看网关日志。`
}
