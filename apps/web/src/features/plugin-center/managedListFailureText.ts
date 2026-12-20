/**
 * 插件设置里 managed-list 集合编辑器（加载/保存/删除）失败的中文指引（P64-A）。
 * 过去这些路径直接把后端英文原文塞进 error 区域；这里按动作与错误特征给出
 * 「失败原因 + 下一步」，并保留原始信息便于排查。
 */
export type ManagedListFailureAction = 'load' | 'save' | 'delete'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

function actionPrefix(action: ManagedListFailureAction): string {
  switch (action) {
    case 'load':
      return '加载条目失败：'
    case 'save':
      return '保存条目失败：'
    default:
      return '删除条目失败：'
  }
}

export function managedListFailureText(action: ManagedListFailureAction, error: unknown): string {
  const raw = rawText(error)
  const prefix = actionPrefix(action)
  if (/HTTP 401|unauthorized|invalid token|session expired/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请重新登录后再试。`
  }
  if (/HTTP 403|forbidden/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）。请确认你有该插件设置的维护权限；无权限请联系管理员授权后重试。`
  }
  if (/HTTP 404|not found|no such|could not find/i.test(raw)) {
    return `${prefix}网关不支持集合设置接口（${raw}）。请先升级网关或重新部署后再试。`
  }
  if (/HTTP 409|conflict|already exists/i.test(raw)) {
    return `${prefix}条目与现有数据冲突（${raw}）。请刷新页面查看最新条目后再修改。`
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
    return `${prefix}系统权限不足（${raw}）。请确认当前账号可执行该操作后重试。`
  }
  return `${prefix}${raw || '未知错误'}。请稍后重试；若持续失败请查看网关日志。`
}
