/**
 * 助手「插件」页加载与下架失败的中文恢复指引（P60-A）。
 * 设置/本地/商店/合并请求任意一路失败过去只显示后端原文；下架失败也只给英文裸串。
 * 这里按状态码与常见错误给出「失败原因 + 下一步」，并保留原始信息便于排查。
 */
export type PluginSectionAction = 'load' | 'delist'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function pluginSectionFailureText(action: PluginSectionAction, error: unknown): string {
  const raw = rawText(error)
  const prefix = action === 'delist' ? '下架插件失败：' : '加载插件设置失败：'
  if (/HTTP 401|unauthorized|invalid token|session expired/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请重新登录后再打开助手设置。`
  }
  if (/HTTP 403|forbidden|permission denied|access denied/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）。请确认你是该助手的维护者；无权限请联系管理员授权后重试。`
  }
  if (/already archived|already_archived|HTTP 409|仓库已归档/i.test(raw)) {
    return `${prefix}仓库已归档或状态已变化（${raw}）。请刷新列表确认最新状态后再操作。`
  }
  if (/HTTP 404|not found|no such|could not find/i.test(raw)) {
    return `${prefix}插件或仓库已不存在（${raw}）。请刷新列表确认是否已被移除。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|timeout|timed out/i.test(raw)) {
    return `${prefix}无法连接网关或 Git 服务（${raw}）。请确认网络与网关可用后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|internal server error/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）。请稍后重试；若持续失败请查看网关日志。`
  }
  return `${prefix}${raw || '未知错误'}。请稍后重试；若持续失败请查看网关日志。`
}
