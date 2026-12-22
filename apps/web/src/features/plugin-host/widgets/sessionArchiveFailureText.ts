/**
 * 归档 / 恢复会话失败的中文原因与下一步。
 *
 * 过去 `runArchiveSession` / `runRestoreSession` 直接把 catch 到的 `error.message` 交给
 * toast 和行内提示：断网时用户只看到 `Failed to fetch`，超时时看到
 * `The operation was aborted`，分不清该重新登录、换会话还是检查网关。
 * HTTP 失败已由 `sessionListApi` → `sessionArchiveError` 给出中文，这里补上网络 / 超时 /
 * 其它原生英文错误的映射，并保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

export function sessionArchiveFailureText(action: 'archive' | 'restore', error: unknown): string {
  const prefix = action === 'archive' ? '归档会话失败：' : '恢复会话失败：'
  const raw = rawText(error)
  if (!raw) return `${prefix}未知错误；请稍后重试，若持续失败请刷新页面后查看网关日志。`
  // 已经带中文前缀的文案（sessionArchiveError / 既有中文提示）原样透传，不重复包装。
  if (raw.startsWith('归档会话失败：') || raw.startsWith('恢复会话失败：')) {
    if (/无法连接网关/.test(raw)) return raw
    if (action === 'restore' && raw.startsWith('归档会话失败：')) return `恢复会话失败：${raw.replace(/^归档会话失败：/, '')}`
    if (action === 'archive' && raw.startsWith('恢复会话失败：')) return `归档会话失败：${raw.replace(/^恢复会话失败：/, '')}`
    return raw
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）；请确认网关进程在运行、网络可达，然后重试。`
  }
  if (/timeout|timed out|abort|The operation was aborted/i.test(raw)) {
    return `${prefix}请求超时或已取消（${raw}）；请稍后重试，若多次超时请检查网络与网关负载。`
  }
  if (/401|unauthorized|未登录|登录已过期|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）；请刷新页面重新登录后再试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有该会话的归档权限（${raw}）；请确认会话归属或重新登录后再试。`
  }
  if (/404|not found|no such|不存在|已删除/i.test(raw)) {
    return `${prefix}会话不存在或已被删除（${raw}）；请刷新会话列表后重新选择。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}请求过于频繁（${raw}）；请稍等片刻后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|网关暂时不可用/i.test(raw)) {
    return `${prefix}网关暂时不可用（${raw}）；请稍后重试，若持续失败请查看网关日志。`
  }
  return `${prefix}${raw}；请稍后重试，若持续失败请刷新页面后查看网关日志。`
}
