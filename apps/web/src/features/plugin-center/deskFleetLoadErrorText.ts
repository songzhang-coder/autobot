/**
 * 云桌物理机机群面板的加载失败文案。
 * 过去 DeskFleetPanel 把所有加载失败都静默成「暂无远程 Worker」，
 * 用户会误以为没有设备；这里按 HTTP 状态给出中文原因与下一步。
 */

export type DeskFleetLoadFailure = {
  /** 网关返回的 HTTP 状态；网络不可达时为空。 */
  status?: number
  /** 服务端原文或 catch 到的 message，用于兜底保留细节。 */
  message?: string
}

export function deskFleetLoadErrorText(failure: DeskFleetLoadFailure): string {
  const status = failure.status
  const detail = (failure.message || '').trim()
  if (status === 404) {
    return '当前网关没有云桌机群接口（网关版本可能过旧）：请把网关升级到最新版本（包含云桌机群接口的版本），然后点「重试」刷新。'
  }
  if (status === 401 || status === 403) {
    return '没有权限读取云桌机群：请重新登录；仍失败时确认当前账号有管理员权限，再点「重试」。'
  }
  if (status === 429) {
    return '读取云桌机群过于频繁：请稍等几秒后点「重试」。'
  }
  if (status !== undefined && status >= 500) {
    return `网关读取云桌机群失败（HTTP ${status}）：请查看网关日志后点「重试」。`
  }
  if (status === undefined && !detail) {
    return '无法连接网关读取云桌机群：请确认网关进程在运行、网络可达，然后点「重试」。'
  }
  if (detail) {
    return `读取云桌机群失败：${detail} 请点「重试」；若反复出现请查看网关日志。`
  }
  return `读取云桌机群失败（HTTP ${status}）：请点「重试」；若反复出现请查看网关日志。`
}
