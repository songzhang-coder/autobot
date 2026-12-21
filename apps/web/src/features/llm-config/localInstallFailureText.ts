/**
 * 首次使用引导「添加本机」失败的中文指引（P88-A）。
 *
 * 过去 `OnboardingCard.addLocalMachine` 的 catch 分支只调 `userFacingError(err)`：
 * 网络错误能得到中文，但 401/403/404/令牌失效/5xx 等会把后端原文直接显示出来，
 * 用户既不知道是哪一类问题，也不知道下一步该做什么。这里按错误特征给出
 * 「中文原因 + 下一步」，并保留原始信息便于排查；空错误不再出现空白或 undefined。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  if (error && typeof error === 'object') {
    const status = (error as { status?: unknown }).status
    if (status !== undefined && status !== null && String(status).trim()) {
      return `HTTP ${String(status).trim()}`
    }
  }
  return String(error ?? '').trim()
}

function detail(raw: string): string {
  return raw ? `（${raw}）` : ''
}

export function localInstallFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '获取本机安装命令失败：'
  const at = detail(raw)
  if (/401|unauthorized|invalid token|session expired|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效${at}。请刷新页面并重新登录后，再点「添加本机」重试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有添加工作环境的权限${at}。请确认登录账号的角色；仍不行请联系管理员授权后再点「添加本机」。`
  }
  if (/runtime token|缺少本机.*令牌|令牌.*(缺失|无效|过期)/i.test(raw)) {
    return `${prefix}本机 runtime 令牌缺失或已失效${at}。请刷新页面后重新点「添加本机」，用新生成的安装命令再执行一次。`
  }
  if (/404|not found|no such|could not find|不存在/i.test(raw)) {
    return `${prefix}当前网关不支持该接口${at}。请确认网关已升级到与页面一致的版本，然后刷新页面重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|deadline exceeded|超时/i.test(raw)) {
    return `${prefix}请求超时${at}。请确认网关与网络可达后，再点「添加本机」重试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|ECONNREFUSED|ECONNRESET|网络不可达/i.test(raw)) {
    return `${prefix}无法连接网关${at}。请确认网关进程在运行、网络可达后，再点「添加本机」重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|gateway timeout|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用${at}。请稍后点「添加本机」重试；若持续失败请查看网关日志（logs/gateway.log）。`
  }
  if (!raw) {
    return `${prefix}未知错误。请稍后点「添加本机」重试；若仍失败请查看网关日志（logs/gateway.log）。`
  }
  return `${prefix}${raw}。请稍后点「添加本机」重试；若仍失败请查看网关日志（logs/gateway.log）。`
}
