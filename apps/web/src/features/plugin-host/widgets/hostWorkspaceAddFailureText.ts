/**
 * 助手设置「工作环境」里添加本机 / 添加云桌面失败的中文指引（P64-A）。
 * 过去 catch 分支直接把后端原文显示出来；这里按添加类型与错误特征给出
 * 「失败原因 + 下一步」，并保留原始信息便于排查。
 */
export type HostWorkspaceAddKind = 'local' | 'cloud'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function hostWorkspaceAddFailureText(kind: HostWorkspaceAddKind, error: unknown): string {
  const raw = rawText(error)
  const prefix = kind === 'local' ? '添加本机失败：' : '添加云桌面失败：'
  if (/HTTP 401|unauthorized|invalid token|session expired/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请重新登录后再试。`
  }
  if (/HTTP 403|forbidden/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）。请确认账号仍然有效；无权限请联系管理员授权后重试。`
  }
  if (/HTTP 404|not found|no such|could not find/i.test(raw)) {
    return `${prefix}网关不支持该接口（${raw}）。请先升级网关或重新部署后再试。`
  }
  if (/timeout|timed out/i.test(raw)) {
    return `${prefix}请求超时（${raw}）。请确认网关与网络可达后重试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|network down/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网络可达与网关可用后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|internal server error/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）。请稍后重试；若持续失败请查看网关日志。`
  }
  if (/permission denied|operation not permitted|access denied/i.test(raw)) {
    return `${prefix}系统权限不足（${raw}）。请确认当前账号可执行该操作后重试。`
  }
  return `${prefix}${raw || '未知错误'}。请稍后重试；若持续失败请查看网关日志。`
}
