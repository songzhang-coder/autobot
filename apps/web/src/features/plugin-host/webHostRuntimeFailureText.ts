/**
 * 宿主通道（主 /ws）动作发送失败的中文原因与下一步（P80-A）。
 *
 * webHostRuntime 在回传权限应答、建立通道、发送消息失败时，过去直接把
 * `err instanceof Error ? err.message : '...'` 交给 pushChatError：气泡里只出现
 * `WebSocket is not open` / `TypeError: ...` 等英文原文，用户既不知道操作有没有送达，
 * 也不知道该等待重连、刷新页面还是重新登录。
 */
export type HostChannelAction = 'permission' | 'connect' | 'send'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

const ACTION_LABEL: Record<HostChannelAction, string> = {
  permission: '回传权限应答',
  connect: '连接会话通道',
  send: '发送消息',
}

const ACTION_NEXT: Record<HostChannelAction, string> = {
  permission: '工具调用仍在等待，请等待自动重连（或刷新页面）后重新点「允许 / 拒绝」；若仍失败请查看网关日志。',
  connect: '请确认网关进程在运行、网络可达；页面会自动重连，也可刷新页面后重试。',
  send: '请等待连接恢复后重试；若持续失败请刷新页面并查看网关日志。',
}

export function hostChannelActionFailureText(action: HostChannelAction, error: unknown): string {
  const label = ACTION_LABEL[action] || '操作'
  const next = ACTION_NEXT[action] || '请稍后重试；若持续失败请刷新页面并查看网关日志。'
  const raw = rawText(error)
  const prefix = `${label}失败：`
  if (!raw) return `${prefix}未知错误。${next}`
  if (/401|unauthorized|invalid token|登录已过期|登录状态已失效|未登录/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后再试。`
  }
  if (/403|forbidden|permission denied/i.test(raw)) {
    return `${prefix}当前账号没有权限执行该操作，请确认登录账号与工作环境归属。`
  }
  if (/websocket|socket|not open|readyState|连接已断开|未连接/i.test(raw)) {
    return `${prefix}会话通道尚未连接（${raw}）。${next}`
  }
  if (/timeout|timed out|超时/i.test(raw)) {
    return `${prefix}请求超时（${raw}）。${next}`
  }
  if (/failed to fetch|network|econnrefused|econnreset|fetch failed/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。${next}`
  }
  if (/JSON|circular|stringify/i.test(raw)) {
    return `${prefix}消息内容无法序列化（${raw}），请刷新页面后重试。`
  }
  return `${prefix}${raw}。${next}`
}
