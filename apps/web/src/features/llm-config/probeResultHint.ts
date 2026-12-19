/**
 * 模型服务商「测试连通性」失败的下一步提示。
 *
 * 服务端会把服务商原始错误（英文、含 JSON/HTTP 状态）透传回来；直接显示时用户只看到
 * `401 Unauthorized` 或 `dial tcp ... no such host`，不知道该改 API Key、Base URL 还是模型名。
 * 这里按 HTTP 状态与常见网络/证书错误给出可操作中文提示，原文仍保留在结果行里供排查。
 */
export type ProbeFailureLike = {
  ok: boolean
  status?: number
  message?: string
}

const CHECKLIST = '请对照下方原始错误检查 Base URL、API Key、模型名与网络，保存后重试。'

export function probeResultHint(result: ProbeFailureLike): string {
  if (!result || result.ok) return ''
  const message = String(result.message || '')
  const status = Number(result.status || 0)

  if (status === 401 || status === 403) {
    return '鉴权失败：API Key 无效、已过期或没有该模型权限。请到服务商控制台确认 Key 与权限后重试。'
  }
  if (status === 404) {
    return '接口不存在（HTTP 404）：请检查 Base URL 是否包含正确的 /v1 路径，以及模型名是否在该服务商可用。'
  }
  if (status === 429) {
    return '请求被限流（HTTP 429）：请稍后重试，或确认账号额度与并发限制。'
  }
  if (status >= 500) {
    return '服务商返回 5xx：对方服务暂时异常，请稍后重试，或临时切换到其他服务商。'
  }
  if (/no such host|name or service not known|temporary failure in name resolution|lookup .* (failed|no such host)/i.test(message)) {
    return '无法解析服务商域名：请检查 Base URL 拼写、DNS 与网络代理设置。'
  }
  if (/connection refused/i.test(message)) {
    return '连接被拒绝：请检查 Base URL 的协议与端口是否正确，以及服务商能否从当前网络访问。'
  }
  if (/timeout|timed out|deadline exceeded|i\/o timeout/i.test(message)) {
    return '连接超时：请检查 Base URL、网络与代理；跨境服务商通常需要代理。'
  }
  if (/x509|certificate|tls handshake/i.test(message)) {
    return 'TLS 证书校验失败：请确认服务商地址与证书有效；自签证书需先在网关信任链中配置。'
  }
  if (/model[^\n]*(not found|does not exist|invalid|unsupported)/i.test(message)) {
    return '模型名不可用：请确认模型名与服务商文档一致（大小写与版本后缀都要匹配）。'
  }
  return `测试失败：${CHECKLIST}`
}
