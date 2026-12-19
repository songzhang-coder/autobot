import { userFacingError } from '../../../shared/api'

/**
 * 聊天操作失败提示：动作标签 + 可操作的中文文案。
 * 直接拼 `String(error)` 会把 `TypeError: Failed to fetch` 这类英文原文丢给用户，
 * 断网/网关重启时完全看不出下一步该做什么；统一走 userFacingError 给出排查方向。
 */
export function chatActionError(action: string, err: unknown): string {
  const label = action.trim() || '操作失败'
  return `${label}：${userFacingError(err)}`
}
