/**
 * R11 / O4b：任务历史页与失败通知的中文错误文案。
 * 所有提示都给出下一步，避免只显示状态码。
 */

export type TaskApiAction = 'load' | 'refresh' | 'pause' | 'resume' | 'rerun' | 'create'

const DEFAULTS: Record<TaskApiAction, string> = {
  load: '加载任务历史失败，请稍后重试。',
  refresh: '刷新任务历史失败，请稍后重试。',
  pause: '暂停唤醒失败，请稍后重试。',
  resume: '恢复唤醒失败，请稍后重试。',
  rerun: '重跑失败，请稍后重试。',
  create: '创建任务失败，请稍后重试。',
}

export function taskApiFailureText(action: TaskApiAction, status: number, detail?: string): string {
  if (status === 401) return '登录已失效，请重新登录后再试。'
  if (status === 403) return '当前账号无权限查看该助手的任务历史，请确认登录账号。'
  if (status === 404) return '找不到该助手或任务记录，请刷新列表后重试。'
  if (status === 409) return '该助手未分配给该节点，请先在节点页改派后重试。'
  if (status === 503) return '节点当前离线，请确认设备上的 AutoAI runtime 已启动并保持在线后重试。'
  if (status === 504) return '节点响应超时，请稍后重试；若持续超时请检查该设备上的 runtime 日志。'
  if (status >= 500) return '网关服务异常，请稍后重试。'
  const text = String(detail || '').trim()
  return text || DEFAULTS[action]
}
