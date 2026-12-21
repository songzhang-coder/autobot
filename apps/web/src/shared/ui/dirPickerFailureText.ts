/**
 * 选择文件夹对话框（DirPickerDialog）读取目录 / 新建文件夹失败的中文原因与下一步（P83-A）。
 * 过去直接走 userFacingError：除了断网，HTTP 401/404/409/5xx 会原样显示成「HTTP 500」等裸错误。
 */
export type DirPickerFailureAction = 'list' | 'mkdir'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

/** 把目录选择失败翻成「原因 + 下一步」，保留原始信息便于排查。 */
export function dirPickerFailureText(action: DirPickerFailureAction, error: unknown): string {
  const raw = rawText(error)
  const prefix = action === 'mkdir' ? '创建文件夹失败：' : '读取目录失败：'
  if (!raw) return `${prefix}未知错误；请稍后点「重试」，若持续失败请刷新页面。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）；请刷新页面重新登录后再操作。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）；请确认工作空间归属或联系管理员授权后重试。`
  }
  if (/404|not found|no such|不存在/i.test(raw)) {
    return `${prefix}目录不存在或已被移动（${raw}）；请返回上一级并刷新目录后重试。`
  }
  if (/409|conflict|already exists|已存在/i.test(raw)) {
    return `${prefix}同名文件夹已存在（${raw}）；请换一个名称后重试。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}操作过于频繁（${raw}）；请稍等片刻后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${prefix}请求超时（${raw}）；请检查网络与工作环境是否在线后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}无法连接网关或工作环境（${raw}）；请确认网关可用、目标设备在线后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）；请稍后重试，若持续失败请查看网关日志。`
  }
  return `${prefix}${raw}；请稍后重试，若持续失败请刷新页面或查看网关日志。`
}
