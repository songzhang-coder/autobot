/**
 * 「帮助 → 提交反馈」失败的中文恢复指引（P59-A）。
 * 与 P58（合并请求合并/关闭）、P57（商店安装/更新/删除）、P52（插件设置加载）不重叠：
 * 这一层只处理反馈提交与「最近提交」列表加载失败，把 HTTP 码/网络错误翻成「原因 + 下一步」。
 */

export type FeedbackAction = 'submit' | 'list'

const ACTION_LABEL: Record<FeedbackAction, string> = {
  submit: '提交失败',
  list: '最近提交加载失败',
}

function rawErrorText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  if (error && typeof error === 'object') {
    const code = (error as { code?: unknown; status?: unknown }).code ?? (error as { status?: unknown }).status
    if (code !== undefined && code !== null && String(code).trim()) return String(code).trim()
  }
  return String(error ?? '').trim()
}

/**
 * 把反馈提交/列表失败翻成可执行的中文提示（已含动作名，可直接 toast 或内联展示）。
 * 成功提示仍由调用方负责。
 */
export function feedbackFailureText(action: FeedbackAction, error: unknown): string {
  const raw = rawErrorText(error)
  const prefix = `${ACTION_LABEL[action] || '操作失败'}：`
  const isList = action === 'list'

  if (/HTTP 401|unauthorized|未登录|登录.*失效|invalid token/i.test(raw)) {
    if (isList) {
      return `${prefix}登录状态已失效（${raw}）。请刷新页面重新登录后再查看最近提交。`
    }
    return `${prefix}登录状态已失效（${raw}）。请刷新页面重新登录；已填写的标题和正文会保留在页面上，重新登录后可再次提交。`
  }
  if (/HTTP 403|forbidden|permission denied|no permission|not allowed|没有权限|无权限/i.test(raw)) {
    if (isList) {
      return `${prefix}当前账号没有查看反馈记录的权限（${raw}）。如果这是团队共用的部署，请让管理员确认你的账号角色。`
    }
    return `${prefix}当前账号没有提交反馈的权限（${raw}）。请让部署管理员确认你的账号角色后再试。`
  }
  if (/HTTP 404|not found|does not exist/i.test(raw)) {
    return `${prefix}当前网关不提供反馈接口（${raw}）。请确认部署版本已包含帮助中心；若刚升级过，请重启网关或升级到最新版本。`
  }
  if (/HTTP 429|too many requests|rate limit|频繁/i.test(raw)) {
    return `${prefix}提交过于频繁（${raw}）。请稍等一会儿再提交，避免重复反馈。`
  }
  if (/HTTP 400|HTTP 422|required|too long|invalid|不能为空|超出长度/i.test(raw)) {
    return `${prefix}标题或正文不符合要求（${raw}）。请填写标题与正文，并精简到标题 200 字、正文 20000 字以内后重试。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|timeout|timed out|could not resolve host|connection refused/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）。请确认网络正常、网关在线后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|gateway timeout/i.test(raw)) {
    return `${prefix}反馈服务暂时不可用（${raw}）。请稍后重试；反复失败请查看网关日志（logs/gateway.log）中与 feedback 相关的报错。`
  }
  return `${prefix}${raw || '未知错误'}。请重试；若仍失败，请查看网关日志（logs/gateway.log）中与 feedback 相关的报错。`
}
