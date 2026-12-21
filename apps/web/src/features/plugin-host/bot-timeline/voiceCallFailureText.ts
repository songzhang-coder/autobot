/**
 * 语音通话失败的中文指引：过去 getUserMedia / 语音桥的英文异常（如
 * `NotAllowedError: Permission denied`）会原样出现在「通话异常」提示里，
 * 用户不知道是权限、设备还是网关配置问题。这里按错误特征给出原因与下一步，并保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

export function voiceCallFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return '未知错误；请检查麦克风权限与网络连接后重试。'
  if (/NotAllowedError|Permission denied|Permission dismissed|麦克风权限|拒绝/i.test(raw)) {
    return '没有麦克风权限；请在浏览器地址栏允许本站使用麦克风后重试。'
  }
  if (/NotFoundError|Requested device not found|no audio|找不到.*麦克风|没有.*设备/i.test(raw)) {
    return '未找到可用的麦克风；请连接或启用麦克风设备后重试。'
  }
  if (/NotReadableError|Could not start audio source|占用|busy/i.test(raw)) {
    return '麦克风被其他程序占用或无法启动；请关闭占用麦克风的应用后重试。'
  }
  if (/getUserMedia|mediaDevices|HTTPS|secure context|媒体设备不可用|NotSupportedError|not supported/i.test(raw)) {
    return '当前页面无法使用麦克风（需要 HTTPS 或 localhost，且浏览器支持语音通话）；请改用 HTTPS 地址或更换浏览器后重试。'
  }
  if (/语音连接失败|WebSocket|websocket|连接失败|connection/i.test(raw)) {
    return '语音连接失败；请检查网络与网关状态后重试。'
  }
  if (/语音上游未配置|not configured|语音服务|502|503|500|bad gateway|服务不可用/i.test(raw)) {
    return '语音服务暂时不可用或未配置；请稍后重试，若持续失败请联系管理员检查网关语音配置。'
  }
  return `通话失败：${raw}；请检查麦克风权限与网络连接后重试。`
}
