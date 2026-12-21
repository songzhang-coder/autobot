/**
 * 回传工具权限应答失败的中文指引（P74-A）。
 *
 * 用户点「允许 / 拒绝」后，应答要经宿主 WebSocket（或桌面端原生桥）送回 runtime；
 * 发送失败时工具调用会一直挂在那里等。过去这里只做
 * `toast.error('回传权限应答失败：' + errorText(err))`：
 * - 断网时显示 `TypeError: Failed to fetch`；
 * - WS 已断开时显示 `Host WebSocket 未连接`；
 * - 登录过期时显示 `HTTP 401 Unauthorized`；
 * 用户既不知道「工具还在等」，也不知道该重连、重新登录还是刷新页面。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && String(error.message || '').trim()) {
    return String(error.message).trim()
  }
  return String(error ?? '').trim()
}

function isNetworkLike(raw: string): boolean {
  return /failed to fetch|load failed|networkerror|network request failed|network down|fetch failed|econnrefused|econnreset|socket hang up/i.test(
    raw,
  )
}

function isSocketLike(raw: string): boolean {
  return /websocket|socket closed|socket is not open|readyState|未连接|连接已断开|已关闭/i.test(raw)
}

function isAuthLike(raw: string): boolean {
  return /HTTP 401|unauthorized|invalid token|登录已过期|登录令牌|登录状态已失效|未登录/i.test(raw)
}

/**
 * 权限应答回传失败：说明「工具还在等」+ 与行为相关的下一步。
 *
 * @param behavior 用户点的是 `allow`（允许）还是 `deny`（拒绝）
 */
export function permissionResponseFailureText(behavior: 'allow' | 'deny', error: unknown): string {
  const action = behavior === 'deny' ? '拒绝' : '允许'
  const prefix = `回传「${action}」失败：权限应答没有送到助手，工具调用仍在等待`
  const raw = rawText(error)
  if (!raw) {
    return `${prefix}。请重试；若反复失败，刷新页面后重新打开该会话。`
  }
  if (isAuthLike(raw)) {
    return `${prefix}。登录状态已失效，请重新登录后再点「${action}」。`
  }
  if (isSocketLike(raw)) {
    return `${prefix}。会话连接已断开，请等待自动重连（或刷新页面）后重新点「${action}」。`
  }
  if (isNetworkLike(raw)) {
    return `${prefix}。无法连接网关，请确认网关进程在运行、网络可达后重试；仍失败请刷新页面。`
  }
  if (/timeout|timed out|超时/i.test(raw)) {
    return `${prefix}。网关或工作环境未在时限内确认，请稍后重试；仍失败请确认工作环境在线。`
  }
  if (/HTTP 404|not found|request not found|已结束|已取消|已超时|expired/i.test(raw)) {
    return `${prefix}。该权限请求已结束（可能已被自动拒绝），请刷新会话查看工具结果。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable/i.test(raw)) {
    return `${prefix}：网关暂时不可用（${raw}）。请稍后重试；仍失败请查看网关日志。`
  }
  return `${prefix}：${raw}。请重试；若反复失败，刷新页面后重新打开该会话。`
}
