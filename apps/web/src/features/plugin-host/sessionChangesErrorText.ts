/**
 * 「变更」页签加载失败的中文指引（P62-A1）。
 * 过去 HostSessionChangesPanel 失败时只展示原始错误，下面还继续渲染「没有改动」空态，
 * 用户会误以为这轮没改过文件、也没有重试入口。这里统一给中文原因 + 下一步。
 */

function rawErrorText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  if (error && typeof error === 'object') {
    const status = (error as { status?: unknown }).status
    if (status !== undefined && status !== null && String(status).trim()) {
      return `HTTP ${String(status).trim()}`
    }
  }
  return String(error ?? '').trim()
}

/** 把变更页签加载失败翻成可操作中文（已含动作名，可直接内联展示）。 */
export function sessionChangesErrorText(error: unknown): string {
  const raw = rawErrorText(error)
  const prefix = '加载会话变更失败：'

  if (/HTTP 404|not found|does not exist|会话不存在|资源不存在/i.test(raw)) {
    return `${prefix}会话不存在或网关未提供变更接口（${raw}）。请确认网关已升级到 v0.2.60 或更高版本、且会话仍在列表中，然后点「重试」。`
  }
  if (/HTTP 401|unauthorized|invalid token|未登录|登录.*(过期|失效)/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请刷新页面重新登录后再点「重试」。`
  }
  if (/HTTP 403|forbidden|permission denied|no permission|没有权限|无权限/i.test(raw)) {
    return `${prefix}当前账号没有查看该会话变更的权限（${raw}）。请确认登录账号有权限，然后点「重试」。`
  }
  if (/HTTP 429|too many requests|rate limit|请求过于频繁|频繁/i.test(raw)) {
    return `${prefix}请求过于频繁（${raw}）。请稍等几秒后点「重试」。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|timeout|timed out|connection refused|could not resolve host/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网关进程在运行、网络可达，然后点「重试」。`
  }
  if (/HTTP 5\d\d|网关暂时不可用|网关内部错误|bad gateway|service unavailable|gateway timeout/i.test(raw)) {
    return `${prefix}网关暂时不可用或内部错误（${raw}）。请稍候点「重试」；反复失败请查看网关日志（logs/gateway.log）中与会话变更相关的报错。`
  }
  return `${prefix}${raw || '未知错误'}。请点「重试」；若反复出现请查看网关日志（logs/gateway.log）中与会话变更相关的报错。`
}
