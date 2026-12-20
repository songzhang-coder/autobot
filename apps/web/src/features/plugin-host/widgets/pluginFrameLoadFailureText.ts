/**
 * 插件内容页（embed）iframe 加载失败的中文原因与下一步（P70-A）。
 *
 * 过去 `PluginEmbedHost` 只显示「插件页面加载失败：{英文原文}」且没有重试入口；
 * 这里按错误特征给出原因与下一步，并支持在空态上点击重试。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function pluginFrameLoadFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '插件页面加载失败：'
  if (!raw) return `${prefix}未知错误；请点击重试，若持续失败请刷新页面。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）；请重新登录后刷新页面再打开插件页。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有权限打开该插件页面（${raw}）；请确认插件已启用并联系管理员授权后重试。`
  }
  if (/404|not found|no such|不存在|已删除/i.test(raw)) {
    return `${prefix}插件页面入口或插件已不存在（${raw}）；请刷新页面，或从插件商店重新安装该插件。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${prefix}请求超时（${raw}）；请检查网络后点击重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）；请确认网络与网关可用后点击重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）；请稍后点击重试，若持续失败请查看网关日志。`
  }
  return `${prefix}${raw}；请点击重试，若持续失败请刷新页面并查看网关日志。`
}
