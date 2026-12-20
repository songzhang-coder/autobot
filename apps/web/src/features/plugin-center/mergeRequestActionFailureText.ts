/**
 * 「合并请求」页「合并 / 关闭」失败的中文恢复指引（P58-A）。
 * 与 P52（提交合并请求 / 设置加载）和 P57（商店安装/更新/删除）不重叠：
 * 这一层只处理维护者合并或关闭 GitLab 合并请求失败，把 HTTP 码翻成「原因 + 下一步」。
 */

export type MergeRequestAction = 'merge' | 'close'

const ACTION_LABEL: Record<MergeRequestAction, string> = {
  merge: '合并失败',
  close: '关闭失败',
}

function rawErrorText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

/**
 * 把合并/关闭合并请求失败翻成可执行的中文提示（已含动作名，可直接 toast）。
 * 成功 toast 仍由调用方负责。
 */
export function mergeRequestActionFailureText(action: MergeRequestAction, error: unknown): string {
  const raw = rawErrorText(error)
  const prefix = `${ACTION_LABEL[action] || '操作失败'}：`

  if (/HTTP 401|unauthorized|未登录|登录.*失效|invalid token/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请刷新页面重新登录后再试。`
  }
  if (/HTTP 403|forbidden|permission denied|no permission|not allowed|没有权限|无权限/i.test(raw)) {
    if (action === 'close') {
      return `${prefix}当前账号没有关闭该合并请求的权限（${raw}）。只有插件群组维护者或提交人可以关闭。`
    }
    return `${prefix}当前账号没有合并权限（${raw}）。只有插件群组维护者可以合并，请联系维护者处理。`
  }
  if (/HTTP 404|not found|does not exist|已被合并|已关闭/i.test(raw)) {
    return `${prefix}该合并请求可能已被合并、关闭或删除（${raw}）。请刷新列表确认状态后再试。`
  }
  if (/conflict|cannot be merged|not mergeable|HTTP 405/i.test(raw)) {
    return `${prefix}与 main 存在冲突或当前状态不可合并（${raw}）。请让提交人先更新分支解决冲突，再回到这里合并。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|timeout|timed out|could not resolve host|connection refused/i.test(raw)) {
    return `${prefix}无法连接插件群组服务（${raw}）。请确认网关网络与 GitLab 可达后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|gateway timeout/i.test(raw)) {
    return `${prefix}插件群组服务暂时不可用（${raw}）。请稍后重试；反复失败请查看网关日志中与 merge-requests 相关的报错。`
  }
  return `${prefix}${raw || '未知错误'}。请刷新列表确认状态后重试；若仍失败，请查看网关日志（logs/gateway.log）中与合并请求相关的报错。`
}
