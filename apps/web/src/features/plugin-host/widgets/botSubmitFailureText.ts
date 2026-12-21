/**
 * 新建/编辑助手保存失败的中文原因与下一步。
 *
 * 过去 `HostBotList` 保存失败只拼「创建失败: <后端英文原文>」直接弹 toast：
 * 用户看不出是登录过期、没有权限、同名冲突还是字段不合法，也不知道该改表单、
 * 换名称还是稍后重试。这里按错误特征给出原因与可执行的下一步，并保留原文兜底。
 */
export type BotSubmitMode = 'create' | 'edit'

function rawText(error: unknown): string {
  // Error 实例一律取 message：message 为空时不要退化成 "Error:" 这类噪声。
  if (error instanceof Error) return error.message.trim()
  return String(error || '').trim()
}

export function botSubmitFailureText(mode: BotSubmitMode, error: unknown): string {
  const action = mode === 'create' ? '创建助手' : '保存助手设置'
  const prefix = `${action}失败：`
  const raw = rawText(error)
  if (!raw) return `${prefix}未知错误；请稍后重试，若持续失败请刷新页面后查看网关日志。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效，请重新登录后再${action}。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有${action}的权限，请让管理员确认账号角色后重试。`
  }
  if (/404|not found|no such|不存在/i.test(raw)) {
    return `${prefix}目标助手或工作环境已不存在（${raw}）；请刷新列表后重新选择，必要时新建助手。`
  }
  if (/409|conflict|already exists|duplicate|同名|重复/i.test(raw)) {
    return `${prefix}已存在同名或重复的配置（${raw}）；请换一个名称或删除重复项后重试。`
  }
  if (/400|422|invalid|validation|required|unprocessable|不能为空|格式/i.test(raw)) {
    return `${prefix}表单内容不合法（${raw}）；请检查助手名称、工作环境与唤醒时段后重试。`
  }
  if (/429|too many requests|rate limit|请求过于频繁/i.test(raw)) {
    return `${prefix}请求过于频繁，请稍等片刻后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${prefix}请求超时，请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}网络不可达，请确认网关与网络状态后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用，请稍后重试。`
  }
  return `${prefix}${raw}；请稍后重试，若持续失败请检查助手配置，或刷新页面后查看网关日志。`
}
