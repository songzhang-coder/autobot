/**
 * 云桌机群面板动作失败的中文指引（P89-A）。
 *
 * 过去 `DeskFleetPanel.addNode` / `act`（排水并迁移、退役、拉取镜像）失败时只调
 * `userFacingError(err)`：网络错误能得到中文，但 401/403/404/503、加入令牌过期、
 * 节点已退役、镜像拉取失败等会把后端英文原文直接弹 toast，用户不知道下一步该
 * 「刷新」节点列表、重新点「添加节点」签发命令，还是确认节点在线/找管理员。
 * 这里按错误特征给出「中文原因 + 下一步」，并保留原文便于排查。
 */
export type DeskFleetAction = 'add-node' | 'drain' | 'retire' | 'pull-image'

const ACTION_LABEL: Record<DeskFleetAction, string> = {
  'add-node': '添加节点',
  drain: '排水并迁移',
  retire: '退役节点',
  'pull-image': '拉取镜像',
}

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

export function deskFleetActionFailureText(action: DeskFleetAction, error: unknown): string {
  const label = ACTION_LABEL[action] || '云桌机群操作'
  const prefix = `${label}失败：`
  const raw = rawText(error)
  const at = detail(raw)

  if (/401|unauthorized|invalid token|session expired|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效${at}。请刷新页面并重新登录后，再点「${label}」重试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有云桌机群管理权限${at}。请确认登录账号的角色；仍不行请联系管理员授权后再试。`
  }
  if (/node retired|节点已退役|已退役/i.test(raw)) {
    return `${prefix}节点已退役${at}。请点「刷新」更新节点列表，改选其它在线节点或重新点「添加节点」签发安装命令。`
  }
  if (/unknown node|node not found|not found|no such node|不存在/i.test(raw)) {
    return `${prefix}节点不存在或已被移除${at}。请点「刷新」更新节点列表后再试。`
  }
  if (/invalid join token|join token expired|加入令牌|令牌已过期|令牌无效/i.test(raw)) {
    return `${prefix}加入令牌缺失或已过期${at}。请重新点「添加节点」签发新的安装命令，再到目标机器上执行。`
  }
  if (/node store unavailable|云桌机群未启用/i.test(raw)) {
    return `${prefix}网关未启用云桌机群存储${at}。请确认网关配置与版本支持云桌机群（或稍后重试）；仍失败请查看网关日志（logs/gateway.log）。`
  }
  if (/docker pull|pull image|manifest|no such image|registry|镜像拉取|image pull/i.test(raw)) {
    return `${prefix}目标节点拉取镜像失败${at}。请确认该节点在线且能访问镜像仓库，然后点「刷新」后重试「${label}」。`
  }
  if (/timeout|timed out|ETIMEDOUT|deadline exceeded|超时/i.test(raw)) {
    return `${prefix}请求超时${at}。请确认目标节点在线、网关与网络可达后，点「刷新」再重试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|ECONNREFUSED|ECONNRESET|网络不可达/i.test(raw)) {
    return `${prefix}无法连接网关${at}。请确认网关进程在运行、网络可达后，点「刷新」再重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|gateway timeout|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用${at}。请稍后点「刷新」再重试；若持续失败请查看网关日志（logs/gateway.log）。`
  }
  if (!raw) {
    return `${prefix}未知错误。请点「刷新」后重试；若仍失败请查看网关日志（logs/gateway.log）。`
  }
  return `${prefix}${raw}。请点「刷新」后重试；若仍失败请查看网关日志（logs/gateway.log）。`
}
