/**
 * 助手本尊 IM 面板的失败指引：
 *  - history：首次拉取历史消息失败
 *  - older：向上翻更早消息失败（过去被静默吞掉，滚动到顶部没有任何反馈）
 *  - media：附件/图片按路径读取 Blob 失败
 *
 * 过去两者都把后端原始错误直接显示在列表空态或附件卡片标题上，用户分不清是
 * 会话不存在、文件已被移除、权限问题还是网络/网关问题。
 */
export type BotImFailureScope = 'history' | 'older' | 'media'

const SCOPE_LABEL: Record<BotImFailureScope, string> = {
  history: '历史消息',
  older: '更早消息',
  media: '附件',
}

const SCOPE_NEXT: Record<BotImFailureScope, string> = {
  history: '请返回列表重新打开该会话后重试；若仍失败请查看网关日志。',
  older: '请稍后点「重试」继续向上翻；若仍失败请刷新会话后重试。',
  media: '请刷新会话后重试；若仍失败请确认附件仍在原路径。',
}

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function botImFailureText(scope: BotImFailureScope, error: unknown): string {
  const raw = rawText(error)
  const label = SCOPE_LABEL[scope]
  if (!raw) return `加载${label}失败：未知错误；${SCOPE_NEXT[scope]}`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `加载${label}失败：登录状态已失效，请重新登录后重试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `加载${label}失败：当前账号没有该会话的权限，请确认会话归属。`
  }
  if (/404|not found|no such file|不存在/i.test(raw)) {
    return scope === 'media'
      ? '附件读取失败：文件可能已被移动或删除，请刷新会话后重试。'
      : '加载历史消息失败：会话可能已不存在，请返回列表重新打开。'
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `加载${label}失败：请求过于频繁；请等待约 1 分钟后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `加载${label}失败：请求超时；请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `加载${label}失败：网络不可达；请确认网关与网络状态后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `加载${label}失败：服务暂时不可用；请稍后重试。`
  }
  return `加载${label}失败：${raw}；${SCOPE_NEXT[scope]}`
}
