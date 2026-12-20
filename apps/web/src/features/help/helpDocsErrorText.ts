/**
 * 帮助页签「已装插件用法」加载失败的中文指引（P62-A2）。
 * 插件文档接口失败时，平台文档是本地内置的、仍然可读；过去只显示原文报错且没有重试入口。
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

const PLATFORM_DOCS_NOTE = '平台文档（内置）仍可正常查看。'

/** 把插件用法加载失败翻成可操作中文（已含动作名，可内联展示）。 */
export function helpDocsErrorText(error: unknown): string {
  const raw = rawErrorText(error)
  const prefix = '加载已装插件用法失败：'

  if (/HTTP 404|not found|does not exist|资源不存在/i.test(raw)) {
    return `${prefix}当前网关不提供插件文档接口（${raw}）。请确认网关已升级到 v0.2.60 或更高版本，然后点「重试」；${PLATFORM_DOCS_NOTE}`
  }
  if (/HTTP 401|unauthorized|invalid token|未登录|登录.*(过期|失效)/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请刷新页面重新登录后点「重试」；${PLATFORM_DOCS_NOTE}`
  }
  if (/HTTP 403|forbidden|permission denied|no permission|没有权限|无权限/i.test(raw)) {
    return `${prefix}当前账号没有读取插件文档的权限（${raw}）。请确认登录账号有权限后点「重试」；${PLATFORM_DOCS_NOTE}`
  }
  if (/HTTP 429|too many requests|rate limit|请求过于频繁|频繁/i.test(raw)) {
    return `${prefix}请求过于频繁（${raw}）。请稍等几秒后点「重试」；${PLATFORM_DOCS_NOTE}`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|timeout|timed out|connection refused|could not resolve host/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网关进程在运行、网络可达后点「重试」；${PLATFORM_DOCS_NOTE}`
  }
  if (/HTTP 5\d\d|网关暂时不可用|网关内部错误|bad gateway|service unavailable|gateway timeout/i.test(raw)) {
    return `${prefix}网关暂时不可用或内部错误（${raw}）。请稍候点「重试」；${PLATFORM_DOCS_NOTE}若反复出现请查看网关日志（logs/gateway.log）。`
  }
  return `${prefix}${raw || '未知错误'}。请点「重试」；${PLATFORM_DOCS_NOTE}若反复出现请查看网关日志（logs/gateway.log）中与帮助文档相关的报错。`
}
