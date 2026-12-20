/**
 * Context Usage 面板加载失败的中文指引（P65-A）。
 * 过去 `HostContextUsage` 直接把后端原文 `String(err)` 塞进错误区；这里按错误特征
 * 给出「失败原因 + 下一步」，并保留原始信息便于排查。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function contextUsageFailureText(error: unknown): string {
  const raw = rawText(error)
  if (/HTTP 401|unauthorized|invalid token|session expired/i.test(raw)) {
    return `加载上下文用量失败：登录状态已失效（${raw}）。请重新登录后再打开此面板。`
  }
  if (/HTTP 403|forbidden/i.test(raw)) {
    return `加载上下文用量失败：当前账号没有权限（${raw}）。请确认该会话归属与你自己的账号后重试。`
  }
  if (/HTTP 404|not found|no such session|session not found/i.test(raw)) {
    return `加载上下文用量失败：会话已不存在或已结束（${raw}）。请重新打开会话后再试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|timeout|timed out/i.test(raw)) {
    return `加载上下文用量失败：无法连接网关（${raw}）。请确认网络可达与网关可用后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|internal server error/i.test(raw)) {
    return `加载上下文用量失败：服务暂时不可用（${raw}）。请稍后重试；若持续失败请查看网关日志。`
  }
  return `加载上下文用量失败：${raw || '未知错误'}。请稍后重试；若持续失败请查看网关日志。`
}
