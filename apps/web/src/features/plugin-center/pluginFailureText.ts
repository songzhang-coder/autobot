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

/**
 * 插件设置加载失败：按错误特征给出中文原因 + 下一步，保留原文兜底。
 * 设置页加载会用到插件动作（x-load-action）与设置对象读取，失败原因常见于
 * 登录过期、账号无权限、插件未安装/未启用、运行时动作未配置、网关不可达。
 */
export function settingsLoadFailureText(error: unknown): string {
  const raw = errorText(error)
  if (!raw) {
    return '插件设置加载失败：未知错误。请点击「重试加载」；若仍失败请刷新页面后再试。'
  }
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效|session expired/i.test(raw)) {
    return `插件设置加载失败：登录状态已失效（${raw}）。请重新登录后再打开设置页。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `插件设置加载失败：当前账号没有权限读取该插件设置（${raw}）。请确认插件是否对当前账号开放，必要时联系管理员。`
  }
  if (/plugin not found|no such plugin|插件不存在|插件已下架/i.test(raw)) {
    return `插件设置加载失败：插件不存在或已下架（${raw}）。请到插件商店重新安装该插件后再打开设置。`
  }
  if (/runtime is not configured|action is not configured|no such action|action not found|plugin action.*not configured/i.test(raw)) {
    return `插件设置加载失败：插件动作未执行（${raw}）。请检查插件是否已启用、运行时动作是否已配置，然后点「重试加载」。`
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed|网络不可达/i.test(raw)) {
    return `插件设置加载失败：无法连接网关（${raw}）。请确认网关进程在运行、网络可达，然后点「重试加载」。`
  }
  return `插件设置加载失败：${raw}；可点击「重试加载」重新读取，若仍失败请检查插件是否已启用。`
}
