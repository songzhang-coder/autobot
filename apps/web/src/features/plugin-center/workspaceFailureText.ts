/**
 * 远控设置失败的中文下一步（P53-A）：工作环境列表的操作（打开远控/启用桌面/更新 runtime/
 * 解绑/改名/添加本机/添加云桌面）过去直接把后端原文弹给用户，常见英文状态与裸 HTTP 码
 * 缺少可执行方向。这里按错误特征给出「失败原因 + 下一步」，原始信息保留便于排查。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function workspaceFailureText(action: string, error: unknown): string {
  const raw = rawText(error)
  const prefix = `${action}失败：`
  if (/HTTP (401|403)|unauthorized|forbidden|invalid token|session expired/i.test(raw)) {
    if (/HTTP 403|forbidden/i.test(raw)) {
      return `${prefix}当前账号没有该工作环境的权限（${raw}）。请确认账号是否被移除或换号，必要时联系管理员。`
    }
    return `${prefix}登录状态已失效（${raw}）。请重新登录后再试；若仍失败请让管理员确认工作环境权限。`
  }
  if (/runtime device not found|HTTP 404|not found|no such device/i.test(raw)) {
    return `${prefix}该工作环境已不在当前账号下（${raw}）。请刷新列表确认设备是否已被解绑，必要时重新添加本机。`
  }
  if (/device offline|device offline or not owned|工作环境离线|设备离线|离线，无法/i.test(raw)) {
    return `${prefix}设备当前离线（${raw}）。请先让该设备上线（打开客户端或检查网络与心跳），再重试。`
  }
  if (/permission denied|operation not permitted|access denied/i.test(raw)) {
    return `${prefix}系统权限不足（${raw}）。请在设备上确认当前账号可操作该目录/进程后重试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down|timeout|timed out/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网关进程在运行、网络可达，然后重试。`
  }
  return `${prefix}${raw || '未知错误'}。请稍后重试；若持续失败请查看网关日志。`
}
