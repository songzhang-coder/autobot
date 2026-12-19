import { userFacingError } from '@/shared/api'

/**
 * 宿主面板操作失败提示：动作标签 + 可操作的中文文案。
 * 上传附件、删除唤醒、删除周期等动作过去直接拼 `error.message`，
 * 断网/网关重启时会显示 `TypeError: Failed to fetch`；统一走 userFacingError。
 */
export function hostActionError(action: string, err: unknown): string {
  const label = action.trim() || '操作失败'
  return `${label}：${userFacingError(err)}`
}
