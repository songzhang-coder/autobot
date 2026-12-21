/**
 * 打开远控（工作环境桌面/浏览器页签）失败的中文原因与下一步。
 *
 * 过去 `AutoAIHostApp` 只拼 `'打开远控失败：' + errorText(err)`，用户看到的是
 * `TypeError: Failed to fetch`、`没有已安装插件声明宿主入口…` 这类原文，既分不清是
 * 工作环境没选、远控插件没装/没启用，还是网关掉线，也不知道下一步该做什么。
 * 这里按错误特征给出原因与下一步，并保留原文兜底，便于排查。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

const PREFIX = '打开远控失败：'

export function remoteOpenFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return `${PREFIX}未知错误；请确认助手已绑定工作环境后重试。`
  if (/工作环境 ?id 为空|工作环境.*为空|没有.*工作环境|workspace.*(empty|missing)/i.test(raw)) {
    return `${PREFIX}当前助手还没有可用的工作环境；请在助手设置里选择已有环境，或点「添加本机 / 添加云桌面」后再打开。`
  }
  if (/远控页签未就绪|页签.*未就绪|tab.*not ready/i.test(raw)) {
    return `${PREFIX}远控页面还没加载出来；请确认「远控」插件已安装并启用，稍等片刻后点「重试」。`
  }
  if (/多个插件声明了宿主入口|multiple.*hostEntry/i.test(raw)) {
    return `${PREFIX}有多个插件同时声明了远控入口，页面无法判定用哪个；请在插件设置里只保留一个「远控」类插件后重试。`
  }
  if (/没有已安装插件声明宿主入口|hostEntry.*(missing|not found)|未安装.*远控/i.test(raw)) {
    return `${PREFIX}没有已安装的插件提供远控入口；请到插件商店安装并启用「远控」插件后重试。`
  }
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${PREFIX}登录状态已失效，请重新登录后再打开远控。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${PREFIX}当前账号没有该工作环境的权限，请确认环境归属或联系管理员授权。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${PREFIX}请求过于频繁，请稍等片刻后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|NetworkError|Failed to fetch|network|网络不可达|fetch failed/i.test(raw)) {
    return `${PREFIX}网关或网络不可达；请确认网关进程与网络状态后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${PREFIX}请求超时；请确认该工作环境在线后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${PREFIX}网关暂时不可用（${raw}）；请稍后重试，若持续失败请查看网关日志。`
  }
  return `${PREFIX}${raw}；请重试，若持续失败请确认工作环境在线并查看网关日志。`
}
