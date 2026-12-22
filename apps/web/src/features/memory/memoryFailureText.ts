/**
 * 记忆页失败文案：按动作 + HTTP 状态给出「哪里失败 + 下一步」的中文提示；
 * 非 HTTP 异常保留原始细节并给重试建议。
 */

export type MemoryFailureAction = 'load' | 'search' | 'create' | 'update' | 'forget'

const ACTION_PREFIX: Record<MemoryFailureAction, string> = {
  load: '加载记忆失败',
  search: '搜索记忆失败',
  create: '新建记忆失败',
  update: '更新记忆失败',
  forget: '忘记记忆失败',
}

export function memoryHttpFailureText(action: MemoryFailureAction, status: number, detail: string): string {
  const raw = String(detail ?? '').trim()
  if (status === 401) return '登录状态已失效，请重新登录后重试。'
  if (status === 403) return '当前账号没有权限访问该助手的记忆，请确认登录账号或助手归属后重试。'
  if (status === 404) {
    if (action === 'update') return '记忆不存在或已被忘记，请刷新列表后重试。'
    if (action === 'forget') return '记忆不存在或已被忘记，请刷新列表后再操作。'
    return raw && raw.includes('记忆') ? raw : '未找到该记忆或该助手，请刷新列表后重试。'
  }
  if (status === 409) {
    if (raw.includes('未分配')) return `${raw}，请先在节点页把助手分配给此节点后重试。`
    if (raw.includes('离线') || /offline/i.test(raw)) {
      return '节点当前离线（runtime 未连接网关），请确认设备上的 AutoAI runtime 已启动并在线后重试。'
    }
    return '该助手未分配给该节点或节点当前离线，请检查节点分配与在线状态后重试。'
  }
  if (status === 503) {
    return '节点当前离线（runtime 未连接网关），请确认设备上的 AutoAI runtime 已启动并在线后重试。'
  }
  if (status === 504) {
    return '记忆请求超时（节点未在时限内响应），请稍后重试；若持续超时请检查该设备上的 runtime 日志。'
  }
  if (status >= 500) return '记忆服务暂时不可用，请稍后重试；若持续失败请查看网关日志。'
  if (status === 400) return raw || '记忆请求参数不合法，请检查记忆层、内容与长度限制后重试。'
  return raw || `请求失败（HTTP ${status}），请稍后重试。`
}

export function memoryFailureText(action: MemoryFailureAction, err: unknown): string {
  const prefix = ACTION_PREFIX[action] || '记忆操作失败'
  let raw = ''
  if (err instanceof Error) raw = String(err.message || '').trim()
  else if (typeof err === 'string') raw = err.trim()
  if (!raw) return `${prefix}：未知错误，请稍后重试。`
  if (/failed to fetch|networkerror|load failed|network request failed/i.test(raw)) {
    return `${prefix}：无法连接网关，请检查网络或网关是否在线后重试。`
  }
  if (/timeout|timed out|超时/i.test(raw)) {
    return `${prefix}：请求超时，请稍后重试；若持续超时请检查节点 runtime 是否在线。`
  }
  return `${prefix}：${raw}，请稍后重试。`
}
