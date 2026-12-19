import { apiErrorMessage } from '@/shared/api'

type UploadErrorBody = { message?: string } | null | undefined

/**
 * 上传失败文案：HTTP 状态/信封 message → 可操作中文，并保留批量上传已成功的数量。
 * 过去这里直接拼 data.message 或 `upload failed: 413`，用户只看到英文或状态码。
 */
export function uploadErrorText(
  res: Pick<Response, 'status' | 'statusText'>,
  body: UploadErrorBody,
  uploadedCount = 0,
): string {
  const message = apiErrorMessage(res, body)
  const detail = uploadedCount > 0 ? `（已成功上传 ${uploadedCount} 个）` : ''
  return message + detail
}
