/**
 * 新建会话失败的中文下一步（P55-A）。
 *
 * 首条消息带附件时，HostChat 会顺带创建会话；过去两条失败路径要么只提示
 * 「创建会话失败」，要么被外层误标成「上传失败」，用户看不出是没选工作环境、
 * 设备离线、网关不可达还是权限问题。这里统一给出原因与下一步，未知消息保留原文。
 */
function rawText(reason: unknown): string {
  if (reason == null) return ''
  if (typeof reason === 'string') return reason.trim()
  if (reason instanceof Error) return reason.message.trim()
  return String(reason).trim()
}

export function sessionCreateErrorText(reason?: unknown): string {
  const raw = rawText(reason)
  if (!raw) {
    return '创建会话失败：没有拿到会话 ID。请确认已选择工作环境（在「添加本机」里确认设备在线），然后重试；若仍失败请查看网关日志。'
  }
  const lower = raw.toLowerCase()
  if (/unauthenticated|unauthorized|invalid token|http 401/.test(lower)) {
    return '创建会话失败：登录已过期或令牌无效，请刷新页面并重新登录后重试。'
  }
  if (/forbidden|http 403/.test(lower)) {
    return '创建会话失败：当前账号没有创建会话的权限，请确认登录账号或联系管理员授权。'
  }
  if (/already exists|conflict|http 409/.test(lower)) {
    return '创建会话失败：同名会话已存在，请刷新会话列表后重试。'
  }
  if (/http 404|not found/.test(lower)) {
    return '创建会话失败：会话接口不可用，可能是网关版本过旧，请升级网关后重试。'
  }
  if (/timeout|timed out|deadline exceeded/.test(lower)) {
    return '创建会话失败：请求超时，请稍候重试，并确认网关与网络状态。'
  }
  if (/failed to fetch|network|connection refused|bad gateway|service unavailable|http 5\d\d/.test(lower)) {
        return '创建会话失败：无法连接网关或网关返回异常，请确认网关进程在运行、网络可达后重试。'
  }
  if (/linux host unavailable|host unavailable|device offline|session is not attached/.test(lower)) {
    return '创建会话失败：工作环境不可用或设备离线，请确认运行该会话的设备在线（离线时重新执行安装命令）后重试。'
  }
  if (/[\u4e00-\u9fff]/.test(raw)) return `创建会话失败：${raw}`
  return `创建会话失败：${raw}。请稍后重试；若持续失败请刷新页面或查看网关日志。`
}
