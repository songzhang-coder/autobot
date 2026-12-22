/**
 * Host 工具权限：WS permission.request → 用户确认 → permission.response。
 */
import { isNativeHost, nativeBridgeMessage, postNative } from './native'

export type HostPermissionRequest = {
  requestId: string
  sessionId?: string
  toolName: string
  title?: string
  description?: string
  input?: unknown
  acpRequestId?: string
  /** O5d / R20：网关下发的时限（RFC3339 或 epoch 毫秒字符串）；缺失则不显示倒计时。 */
  expiresAt?: string
}

let sendViaWeb: ((payload: Record<string, unknown>) => void) | null = null

export function setHostPermissionSender(
  send: ((payload: Record<string, unknown>) => void) | null,
): void {
  sendViaWeb = send
}

export function summarizePermissionInput(input: unknown): string {
  if (input == null) return ''
  try {
    const text = JSON.stringify(input, null, 2)
    return text.length > 800 ? text.slice(0, 800) + '…' : text
  } catch {
    return String(input)
  }
}

export function permissionToolLabel(toolName: string): string {
  const name = String(toolName || '').trim()
  return name || '工具'
}

export function sendPermissionResponse(
  req: HostPermissionRequest,
  behavior: 'allow' | 'deny',
  updatedInput?: Record<string, unknown>,
): void {
  const payload: Record<string, unknown> = {
    type: 'permission.response',
    sessionId: String(req.sessionId || '').trim(),
    requestId: String(req.requestId || '').trim(),
    behavior,
    toolName: String(req.toolName || '').trim(),
  }
  if (req.acpRequestId) payload.acpRequestId = req.acpRequestId
  if (updatedInput) payload.updatedInput = updatedInput
  if (isNativeHost()) {
    postNative(nativeBridgeMessage('permissionResponse', payload))
    postNative({ type: 'permissionBlocking', blocking: false })
    return
  }
  if (sendViaWeb) {
    sendViaWeb(payload)
    return
  }
  throw new Error('Host WebSocket 未连接')
}
