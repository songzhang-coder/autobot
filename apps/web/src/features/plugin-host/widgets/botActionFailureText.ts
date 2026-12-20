/**
 * 助手列表操作失败的中文指引（P66-A）。
 * 过去暂停/恢复、删除、迁移工作区失败时只把后端原文拼在提示里；这里按动作与
 * 错误特征给出「失败原因 + 下一步」，并保留原始信息便于排查。
 */
export type BotAction = 'toggle' | 'delete' | 'migrate'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

function actionPrefix(action: BotAction): string {
  switch (action) {
    case 'delete':
      return '删除助手失败：'
    case 'migrate':
      return '迁移助手工作区失败：'
    default:
      return '更新助手状态失败：'
  }
}

export function botActionFailureText(action: BotAction, error: unknown): string {
  const raw = rawText(error)
  const prefix = actionPrefix(action)
  if (/HTTP 401|unauthorized|invalid token|session expired/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请重新登录后再试。`
  }
  if (/HTTP 403|forbidden/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）。请确认你对该助手有维护权限；无权限请联系管理员授权后重试。`
  }
  if (/HTTP 404|not found|no such|does not exist/i.test(raw)) {
    return `${prefix}助手不存在或已被删除（${raw}）。请刷新列表后再操作。`
  }
  if (/linux host unavailable|workspace.*unavailable|no such workspace|workspace not found/i.test(raw)) {
    return `${prefix}目标工作区当前不可用（${raw}）。请确认工作区在线，或重新选择工作区后再试。`
  }
  if (/HTTP 409|conflict|already exists/i.test(raw)) {
    return `${prefix}操作与当前数据冲突（${raw}）。请刷新列表查看最新状态后再试。`
  }
  if (/busy|already running|in progress/i.test(raw)) {
    return `${prefix}助手正在运行或处理其他任务（${raw}）。请稍后等待当前任务结束再试。`
  }
  if (/HTTP 429|too many requests|rate limit/i.test(raw)) {
    return `${prefix}操作过于频繁（${raw}）。请稍等片刻后重试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|timeout|timed out/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网络可达与网关可用后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|internal server error/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）。请稍后重试；若持续失败请查看网关日志。`
  }
  if (/permission denied|operation not permitted|access denied/i.test(raw)) {
    return `${prefix}系统权限不足（${raw}）。请确认当前账号与工作区可执行该操作后重试。`
  }
  return `${prefix}${raw || '未知错误'}。请稍后重试；若持续失败请查看网关日志。`
}
