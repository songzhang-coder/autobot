/**
 * 助手头像选择/读取失败的指引（配合 HostBotProfileSection → onAvatarPickError 的 toast）。
 *
 * 过去直接把 `createImageBitmap` 的英文异常拼进 toast（如
 * “头像处理失败: The source image could not be decoded.”），用户不知道换张图还是格式问题。
 * 这里按错误特征给出原因与下一步，并保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

export function avatarPickFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return '未知错误；请换一张 JPG/PNG 图片重试，或点「移除」使用文字头像。'
  if (/图片太大|too large|太大了/i.test(raw)) {
    return '图片压缩后仍然过大；请换一张尺寸更小的图片（建议 200KB 以内），或点「移除」使用文字头像。'
  }
  if (/无法处理图片|could not be decoded|NotSupportedError|InvalidStateError|EncodingError|unsupported image|decode/i.test(raw)) {
    return '图片无法读取或格式不受支持；请换一张 JPG/PNG 图片重试，或点「移除」使用文字头像。'
  }
  if (/QuotaExceeded|out of memory|内存不足|SecurityError|tainted/i.test(raw)) {
    return '浏览器内存不足或无法处理这张图片；请换一张更小的图片重试，或点「移除」使用文字头像。'
  }
  return `${raw}；请换一张 JPG/PNG 图片重试，或点「移除」使用文字头像。`
}
