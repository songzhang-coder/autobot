import { apiErrorMessage } from '@/shared/api'

type SessionActionBody = { message?: string } | null | undefined

/**
 * 会话归档/取消归档失败文案：HTTP 状态与信封 message → 可操作中文。
 * 过去直接拼 `res.statusText || res.status`，用户只看到
 * `归档会话失败: Internal Server Error` 或 `恢复会话失败: 404`。
 */
export function sessionArchiveError(
  action: '归档会话' | '恢复会话',
  res: Pick<Response, 'status' | 'statusText'>,
  body: SessionActionBody,
): string {
  return `${action}失败：${apiErrorMessage(res, body)}`
}
