/**
 * 工作环境列表加载失败的中文恢复指引（P63-A）。
 * 远控设置初始化读取 listTerminals 失败时过去只显示后端英文原文且没有恢复入口；
 * 这里按错误特征给出「失败原因 + 下一步」，由面板配合「重试加载」按钮。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function workspaceLoadFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '加载工作环境失败：'
  if (/HTTP 401|unauthorized|invalid token|session expired/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请重新登录后点「重试加载」；若仍失败请让管理员确认账号状态。`
  }
  if (/HTTP 403|forbidden/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）。请确认账号是否被移除，或联系管理员授权后点「重试加载」。`
  }
  if (/HTTP 404|not found|no such|missing endpoint/i.test(raw)) {
    return `${prefix}网关缺少工作环境接口（${raw}）。请先升级网关或重新部署后再点「重试加载」。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|timeout|timed out/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网关进程在运行、网络可达，然后点「重试加载」。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|internal server error/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）。请稍后点「重试加载」；若持续失败请查看网关日志。`
  }
  return `${prefix}${raw || '未知错误'}。请点「重试加载」；若持续失败请查看网关日志。`
}
