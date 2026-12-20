/**
 * 聊天里打开文件 / 定位目录失败的中文原因与下一步（P70-A）。
 *
 * `ChatRepoFacade` 过去把 `err.message` 直接弹 toast，用户看不懂英文异常或不知道
 * 是文件已移动、权限不足还是网关不可达；这里区分打开文件与定位目录两种动作。
 */
export type WorkbenchFileAction = 'open' | 'reveal'

function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function workbenchFileOpenFailureText(action: WorkbenchFileAction, error: unknown): string {
  const raw = rawText(error)
  const prefix = action === 'reveal' ? '定位目录失败：' : '打开文件失败：'
  if (!raw) return `${prefix}未知错误；请重试，若持续失败请刷新页面。`
  if (/401|unauthorized|invalid token|登录已过期|未登录|登录状态已失效/i.test(raw)) {
    return `${prefix}登录状态已失效（${raw}）；请重新登录后重试。`
  }
  if (/403|forbidden|permission denied|access denied|无权限/i.test(raw)) {
    return `${prefix}当前账号没有权限（${raw}）；请确认工作空间归属或联系管理员授权后重试。`
  }
  if (/文件不存在|目录不存在|no such file|no such directory|not found|404|不存在/i.test(raw)) {
    if (action === 'reveal') {
      return `${prefix}目录不存在或已移动（${raw}）；请刷新文件树后重试。`
    }
    return `${prefix}文件不存在或已移动（${raw}）；请刷新文件列表后重试。`
  }
  if (/timeout|timed out|ETIMEDOUT|超时/i.test(raw)) {
    return `${prefix}请求超时（${raw}）；请检查网络后重试。`
  }
  if (/ECONNREFUSED|ECONNRESET|network|fetch failed|Failed to fetch|网络不可达/i.test(raw)) {
    return `${prefix}无法连接网关（${raw}）；请确认网络与网关可用后重试。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|服务暂时不可用/i.test(raw)) {
    return `${prefix}服务暂时不可用（${raw}）；请稍后重试，若持续失败请查看网关日志。`
  }
  return `${prefix}${raw}；请重试，若持续失败请刷新页面后查看网关日志。`
}
