/** 插件页常见失败的中文恢复指引（P52-A：不重复通用 HTTP 错误映射）。 */
function errorText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

/** 「提交合并请求」失败：按常见 Git 输出给出下一步，避免只显示英文原文。 */
export function mergeRequestFailureText(error: unknown): string {
  const raw = errorText(error)
  if (/not a git repository|不是.*git.*仓库/i.test(raw)) {
    return '提交失败：当前插件目录不是 Git 仓库。请重新从商店安装该插件，或在插件目录初始化 Git 仓库后重试。'
  }
  if (/no configured push destination|does not appear to be a git repository|src refspec/i.test(raw)) {
    return '提交失败：插件仓库未配置可推送的远端。请先为 autoai-plugins/<插件> 添加远端仓库（git remote add origin …），再重试。'
  }
  if (/authentication failed|could not read Username|permission denied.*publickey|access denied|invalid username or password/i.test(raw)) {
    return '提交失败：推送鉴权失败。请检查该插件仓库的 SSH key 或 token 是否有效且具备写权限。'
  }
  if (/non-fast-forward|fetch first|! \[rejected\]/i.test(raw)) {
    return '提交失败：远端已有新提交。请先在「本地」页点更新（git pull）处理冲突后再提交合并请求。'
  }
  return `提交失败：${raw || '未知错误'}；请检查网络、远端仓库与权限后重试。`
}

/** 插件设置加载失败：给出重试入口与后续排查方向。 */
export function settingsLoadFailureText(error: unknown): string {
  const raw = errorText(error)
  return `插件设置加载失败：${raw || '未知错误'}；可点击「重试加载」重新读取，若仍失败请检查插件是否已启用。`
}
