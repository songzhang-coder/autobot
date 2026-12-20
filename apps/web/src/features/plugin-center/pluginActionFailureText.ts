/**
 * 插件卡片「安装 / 更新 / 删除」失败的中文恢复指引（P57-A）。
 * 与 P52（提交合并请求 / 设置加载）和 P56（插件事件派发）不重叠：
 * 这一层只处理商店动作落库失败，把 HTTP 码与 git/磁盘错误翻成「原因 + 下一步」。
 */

export type PluginActionKind = 'install' | 'update' | 'remove'

const ACTION_LABEL: Record<PluginActionKind, string> = {
  install: '安装插件',
  update: '更新插件',
  remove: '删除插件',
}

function rawErrorText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

/**
 * 把插件动作失败翻成可执行的中文提示。
 * 注意：成功 toast 仍由调用方负责，这里只返回失败文案（已含动作名，可直接展示）。
 */
export function pluginActionFailureText(action: PluginActionKind, error: unknown): string {
  const raw = rawErrorText(error)
  const label = ACTION_LABEL[action] || '插件操作'
  const prefix = `${label}失败：`

  if (/HTTP 404|not found|no such plugin|插件不存在/i.test(raw)) {
    return `${prefix}商店里没有这个插件（${raw}）。请刷新商店后再试；若商店条目已下架，请让管理员重新上架。`
  }
  if (/HTTP 409|already installed|已经安装/i.test(raw)) {
    return `${prefix}这个插件已经在当前助手安装（${raw}）。请改为点「更新」，或在「我的插件」里先删除再安装。`
  }
  if (/HTTP 401|unauthorized|未登录|登录.*失效/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）。请刷新页面重新登录后再操作。`
  }
  if (/HTTP 403|forbidden|permission denied|no permission|没有权限|无权限/i.test(raw)) {
    return `${prefix}当前账号没有权限执行该操作（${raw}）。请让助手管理员确认插件管理权限，或改用有权限的账号。`
  }
  if (/could not resolve host|unable to access|connection refused|timeout|timed out|network is unreachable/i.test(raw)) {
    return `${prefix}拉取插件仓库失败（${raw}）。请确认网关能访问插件仓库地址、网络与 DNS 正常，然后重试。`
  }
  if (/no space left|disk full|read-only file system|磁盘/i.test(raw)) {
    return `${prefix}写入插件目录失败（${raw}）。请检查网关磁盘剩余空间与目录权限后重试。`
  }
  if (/HTTP 5\d\d|bad gateway|service unavailable|gateway timeout/i.test(raw)) {
    return `${prefix}网关暂时不可用（${raw}）。请确认网关进程在运行，稍后重试；反复失败请查看网关日志。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed/i.test(raw)) {
    return `${prefix}无法连接网关。请确认网关进程在运行、网络可达，然后重试。`
  }
  return `${prefix}${raw || '未知错误'}。请稍后重试；若仍失败，请查看网关日志（logs/gateway.log）中与插件相关的报错。`
}
