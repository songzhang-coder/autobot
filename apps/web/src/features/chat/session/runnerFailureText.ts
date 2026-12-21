/**
 * 会话 runner 未识别错误的兜底文案（P92-A）。
 *
 * 过去 `humanizeSessionErrorHeadline` 对没写进映射表的错误直接返回原文，
 * 用户在聊天里会看到 `context deadline exceeded`、`connect: connection refused`
 * 这类裸英文，而且看不出能不能重试。这里按错误特征给中文原因 + 下一步，
 * 已经是中文的原文保持不动（避免把模型/网关的中文提示再包一层）。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

const CJK = /[\u4e00-\u9fff]/

export function runnerFailureText(error: unknown): string {
  const raw = rawText(error)
  const prefix = '会话执行失败：'
  if (!raw) return `${prefix}没有拿到具体错误；请重新发送一条消息，若持续失败请刷新页面或查看网关日志。`
  if (CJK.test(raw)) return raw
  if (/context deadline exceeded|deadline exceeded|timeout|timed out|ETIMEDOUT|i\/o timeout/i.test(raw)) {
    return `${prefix}模型或工具长时间没有响应（请求超时）；请重新发送，若总在同一工具上超时请缩小任务范围后重试。`
  }
  if (/connection refused|connection reset|ECONNREFUSED|ECONNRESET|no such host|network is unreachable|dial tcp|broken pipe|unexpected EOF|EOF|TLS handshake/i.test(raw)) {
    return `${prefix}无法连接模型服务或网关（连接被拒绝/中断）；请确认网关进程在运行、网络可达，然后重新发送。`
  }
  if (/401|unauthorized|invalid token|403|forbidden|permission denied|access denied|EACCES|not permitted/i.test(raw)) {
    return `${prefix}登录状态或权限不足（${raw}）；请刷新页面重新登录，或换一个有权限的工作环境后再试。`
  }
  if (/429|too many requests|rate limit/i.test(raw)) {
    return `${prefix}请求过于频繁（被限流）；请稍等片刻后重新发送。`
  }
  if (/ENOSPC|no space left|disk quota exceeded/i.test(raw)) {
    return `${prefix}工作区磁盘空间不足；请清理文件（如临时产物、旧会话附件）后重新发送。`
  }
  if (/\bout of memory\b|\bOOM\b|signal:\s*killed|SIGKILL|\bkilled\b/i.test(raw)) {
    return `${prefix}会话进程被系统终止（可能是内存不足或被主动 kill）；请缩小任务规模后重新发送，若反复出现请查看网关日志。`
  }
  if (/context canceled|operation was canceled|canceled by user|cancelled/i.test(raw)) {
    return `${prefix}本次执行已被取消；如需继续请重新发送一条消息。`
  }
  if (/50\d|internal server error|bad gateway|service unavailable|gateway timeout/i.test(raw)) {
    return `${prefix}网关暂时不可用（服务端错误）；请稍后重试，若持续失败请查看网关日志。`
  }
  return `${prefix}${raw}；请重新发送一条消息，若持续失败请刷新页面或查看网关日志。`
}
