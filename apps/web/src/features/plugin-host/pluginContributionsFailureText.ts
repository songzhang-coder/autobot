/**
 * 插件清单（contributions：页签类型 / 宿主入口 / 设置项 / 槽位）加载失败的中文原因与下一步。
 *
 * 过去 `refreshPluginContributions` 的失败只在控制台 `console.warn`，界面上表现为
 * 「暂无可新增的插件」或页签类型凭空消失，用户分不清是登录过期、没权限、
 * 网关版本太旧（没有该接口），还是网关/网络不可用。这里按错误特征给出下一步，
 * 并保留原文兜底，便于排查。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

const PREFIX = '加载插件清单失败：'

export function pluginContributionsFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return `${PREFIX}未知错误；请重试，若持续失败请查看网关日志。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${PREFIX}登录状态已失效，请重新登录后再刷新插件清单。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${PREFIX}当前账号没有读取插件清单的权限，请确认账号权限或联系管理员。`
  }
  if (/404|not found|no such endpoint|未实现|unknown method/i.test(raw)) {
    return `${PREFIX}网关没有插件清单接口（404）；请确认网关版本与页面一致，升级网关或重启后再试。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${PREFIX}请求过于频繁，请稍等片刻后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|NetworkError|Failed to fetch|network|网络不可达|fetch failed/i.test(raw)) {
    return `${PREFIX}网关或网络不可达；请确认网关进程与网络状态后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${PREFIX}请求超时；请确认网关在线后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${PREFIX}网关暂时不可用（${raw}）；请稍后重试，若持续失败请查看网关日志。`
  }
  return `${PREFIX}${raw}；请重试，若持续失败请确认网关在线并查看网关日志。`
}
