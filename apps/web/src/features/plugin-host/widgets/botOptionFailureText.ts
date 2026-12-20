/**
 * 助手设置里各类选项列表（工作环境 / 模型服务商 / channel 插槽 / wake 插槽 / 助手列表）
 * 加载失败时的中文指引。
 *
 * 过去这些列表加载失败会把后端英文原文直接塞进下拉框空态或 toast，用户看不出是
 * 登录过期、权限不足还是网关过旧。这里按错误特征给出原因与下一步，并保留原文兜底。
 */
export type BotOptionKind = 'workspace' | 'model' | 'channel' | 'wake' | 'bots'

const KIND_LABEL: Record<BotOptionKind, string> = {
  workspace: '工作环境',
  model: '模型服务商',
  channel: 'channel 插槽',
  wake: 'wake 插槽',
  bots: '助手列表',
}

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function botOptionFailureText(kind: BotOptionKind, error: unknown): string {
  const raw = rawText(error)
  const label = KIND_LABEL[kind]

  // 模型列表的两个已知业务空态：缺 llm 插件 / 尚无会话可借用终端。
  // 这两种不是故障，直接给默认模型说明，避免用户以为一定要选模型。
  if (kind === 'model' && /^插件未安装:\s*llm$/i.test(raw)) {
    return '加载模型服务商失败：未安装 llm 插件（LLM Switch）；不选择时使用网关默认模型（数据库默认或环境变量 LLM_*）。'
  }
  if (kind === 'model' && raw === '无会话的动作调用须指定终端') {
    return '加载模型服务商失败：暂时无法列出模型服务商；不选择时使用网关默认模型（数据库默认或环境变量 LLM_*）。'
  }

  if (!raw) return `加载${label}失败：未知错误；请稍后重试。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `加载${label}失败：登录状态已失效，请重新登录后重试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `加载${label}失败：当前账号没有该操作权限，请联系管理员确认。`
  }
  if (/404|not found/i.test(raw)) {
    return `加载${label}失败：接口不存在，网关可能过旧；请升级网关或刷新页面后重试。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `加载${label}失败：请求过于频繁；请稍等片刻再重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `加载${label}失败：请求超时；请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `加载${label}失败：网络不可达；请确认网关与网络状态后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `加载${label}失败：服务暂时不可用；请稍后重试。`
  }
  return `加载${label}失败：${raw}；请稍后重试，若持续失败请检查网关日志。`
}
