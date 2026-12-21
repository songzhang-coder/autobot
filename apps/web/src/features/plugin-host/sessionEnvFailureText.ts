/**
 * 会话环境（/api/sessions/overrides）读写失败的中文指引（P72-A）。
 *
 * 过去宿主「加载会话环境失败」与插件页「插件 X 写会话环境失败」直接把
 * `errorText(error)` 拼在中文后面：断网时出现 `TypeError: Failed to fetch`，
 * 插件越权/键归属校验时只显示「环境变量 X …」原文，用户看不出是权限问题、
 * 会话已结束还是网关不可达。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

function isNetworkLike(raw: string): boolean {
  return /failed to fetch|load failed|networkerror|network request failed|network down|fetch failed/i.test(
    raw,
  )
}

function isAuthLike(raw: string): boolean {
  return /HTTP 401|unauthorized|invalid token|登录已过期|登录令牌|登录状态已失效|未登录/i.test(raw)
}

/** 加载会话环境（GET /api/sessions/overrides）失败：原因 + 下一步。 */
export function sessionEnvLoadFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return '加载会话环境失败：未知错误；请刷新页面重试，若持续失败请检查网关日志。'
  if (isNetworkLike(raw) || /timeout|timed out|超时/i.test(raw)) {
    return '加载会话环境失败：无法连接网关。请确认网关进程在运行、网络可达后刷新页面重试。'
  }
  if (isAuthLike(raw)) {
    return '加载会话环境失败：登录状态已失效。请重新登录后再打开该会话。'
  }
  if (/HTTP 403|forbidden|无权限/i.test(raw)) {
    return '加载会话环境失败：当前账号没有读取该会话环境的权限。请确认会话归属后重新登录再试。'
  }
  if (/HTTP 404|session not found|会话不存在/i.test(raw)) {
    return `加载会话环境失败：会话不存在或尚未同步（${raw}）。请从左侧重新选择会话后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|会话终端不可用/i.test(raw)) {
    return `加载会话环境失败：网关或会话终端暂时不可用（${raw}）。请稍后重试；若持续失败请查看网关日志。`
  }
  return `加载会话环境失败：${raw}；请刷新页面重试，若持续失败请查看网关日志。`
}

/** 插件写会话环境（PATCH /api/sessions/overrides，带 caller）失败：原因 + 下一步。 */
export function pluginSessionEnvWriteFailureText(caller: string, error: unknown): string {
  const name = String(caller || '').trim()
  const prefix = name ? `插件 ${name} 写会话环境失败` : '插件写会话环境失败'
  const raw = rawText(error)
  if (!raw) return `${prefix}：未知错误；请刷新插件页后重试。`
  if (isNetworkLike(raw) || /timeout|timed out|超时/i.test(raw)) {
    return `${prefix}：无法连接网关。请确认网关进程在运行、网络可达后重试。`
  }
  if (isAuthLike(raw)) {
    return `${prefix}：登录状态已失效。请重新登录后重试。`
  }
  if (
    /HTTP 403|forbidden|只能由|不能写入|未在任何已安装插件|未在插件|不在插件|归属插件|只能由用户设置|是密钥或 JSON 值/i.test(
      raw,
    )
  ) {
    return `${prefix}：该插件无权写入此会话环境（${raw}）。请确认该键已在插件 env.schema 中声明并启用对应插件。`
  }
  if (/HTTP 404|session not found|会话不存在/i.test(raw)) {
    return `${prefix}：当前会话不存在或已结束。请重新选择会话后再打开该插件。`
  }
  if (/会话终端不可用|HTTP 502|HTTP 503|bad gateway|service unavailable/i.test(raw)) {
    return `${prefix}：会话终端或网关暂时不可用（${raw}）。请确认工作环境在线后重试。`
  }
  return `${prefix}：${raw}；请重试，若持续失败请刷新页面并查看网关日志。`
}
