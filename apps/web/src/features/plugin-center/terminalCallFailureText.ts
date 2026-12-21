/**
 * 「本地」插件卡片的终端级调用失败提示。
 *
 * 过去 `TerminalCallRows` 把服务端 `call.error` 原文直接塞进详情列（title 与文本），
 * 用户看不出是登录过期、没有权限、插件已卸载、终端离线还是超时，也不知道下一步做什么。
 * 这里按错误特征给出中文原因与下一步，并保留原文兜底；空错误不再留下空白解释。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

export function terminalCallFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '终端调用失败：'
  if (!raw) return `${prefix}未知错误；请稍后重试或刷新页面。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后再试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有操作该插件的权限，请让管理员确认账号角色或插件归属。`
  }
  if (/404|not found|no such|不存在|未安装|已卸载/i.test(raw)) {
    return `${prefix}插件或终端不存在，请在商店确认插件已安装后刷新页面。`
  }
  if (/offline|disconnect|not online|no terminal|终端不在线|终端离线/i.test(raw)) {
    return `${prefix}目标终端不在线，请确认对应工作环境已启动并重新登录终端。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}请求过于频繁，请稍等片刻后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|deadline exceeded|超时/i.test(raw)) {
    return `${prefix}执行超时，请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}网络不可达，请确认网关与网络状态后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}），请稍后重试。`
  }
  return `${prefix}${raw}；请稍后重试，若持续失败请刷新页面后查看网关日志。`
}
