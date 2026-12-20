/**
 * 聊天通道（WebSocket）错误帧的中文下一步（P54-A）。
 * 网关/执行端以 `{error:true,message:"..."}` 直接回英文原文（如 session not found、
 * session is not attached、linux host unavailable），过去原样出现在对话错误气泡里；
 * 这里按已知错误给出原因与下一步，未知消息保留原文便于排查。
 */
function rawText(message: unknown): string {
  if (typeof message === 'string') return message.trim()
  if (message instanceof Error && message.message.trim()) return message.message.trim()
  return String(message ?? '').trim()
}

export function chatStreamErrorText(message: unknown): string {
  const raw = rawText(message)
  if (!raw) return '会话出错了，请稍后重试；若持续失败请查看网关日志。'
  const lower = raw.toLowerCase()
  if (/unauthenticated|unauthorized|invalid token|session expired|http 401/.test(lower)) {
    return '登录已过期或令牌无效：请刷新页面并重新登录后再试。'
  }
  if (/forbidden|http 403/.test(lower)) {
    return '当前账号没有权限操作该会话：请确认登录账号，或联系管理员授权后重试。'
  }
  if (/session not found|no such session|http 404/.test(lower)) {
    return '会话不存在或不属于当前账号：请刷新页面并从会话列表重新打开；旧链接可能已失效。'
  }
  if (/session is not attached|not attached/.test(lower)) {
    return '会话还没连上执行端（本机 runtime）：请打开「添加本机」确认设备在线，再重试发送。'
  }
  if (/linux host unavailable|host unavailable|device offline/.test(lower)) {
    return '工作环境不可用或设备离线：请确认运行该会话的设备在线（离线时重新执行安装命令），然后重试。'
  }
  if (/plugin action runtime is not configured/.test(lower)) {
    return '插件动作未启用：请先安装并启用对应插件，或刷新页面后重试。'
  }
  if (/timeout|timed out/.test(lower)) {
    return '请求超时：请稍候重试，并确认网络与网关状态。'
  }
  if (/failed to fetch|network|websocket|disconnect|connection refused/.test(lower)) {
    return '无法连接网关：请确认网关进程在运行、网络可达；页面会自动重连后重试。'
  }
  if (/[\u4e00-\u9fff]/.test(raw)) return raw
  return `${raw}。请稍后重试；若持续失败请刷新页面或查看网关日志。`
}
