/**
 * v2 节点（runtime node）管理页的纯逻辑：状态文案、审计查询串、改名校验、
 * 一次性令牌弹层状态机。**不接受也不保存任何真实明文令牌**（只在内存里短暂停留）。
 */

export type NodeStatusLike = {
  online?: boolean
  status?: string
  assignedBotCount?: number
}

export type TokenInfo = {
  nodeId: string
  tokenPrefix: string
}

/** 一次性令牌弹层状态：plaintext 只在内存，关闭即清空。 */
export type TokenRevealState = {
  nodeId: string
  tokenPrefix: string
  plaintext: string
  copied: boolean
}

export type AuditQuery = {
  limit: number
  beforeId?: number
  eventType?: string
}

export type AuditPageLike = {
  items: unknown[]
  nextBeforeId?: number | null
}

/** 节点名最大字符数（与后端 PATCH /api/runtime/nodes/<ref> 校验一致）。 */
export const NODE_NAME_MAX_RUNES = 64

/** 生成 `rt-` + 16 位小写 hex（与网关 CreateNode 的 nodeId 规则一致）。 */
export function generateNodeId(): string {
  const bytes = new Uint8Array(8)
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  }
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')
  return 'rt-' + hex
}

/** 深链 /settings/nodes：直接打开节点管理弹层。 */
export function isNodesSettingsPath(pathname: string): boolean {
  const normalized = String(pathname || '').replace(/\/+$/, '')
  return normalized === '/settings/nodes'
}

/** 节点名称本地校验：去首尾空白后必须为 1..64 个字符（空串表示通过）。 */
export function nodeNameError(name: string): string {
  const trimmed = String(name || '').trim()
  const runes = [...trimmed].length
  if (runes === 0 || runes > NODE_NAME_MAX_RUNES) {
    return `节点名称需为 1..${NODE_NAME_MAX_RUNES} 个字符`
  }
  return ''
}

/** 审计查询串：只带非空过滤项，limit 始终显式给出，便于分页复跑。 */
export function nodeAuditQuery(query: AuditQuery): string {
  const params = new URLSearchParams()
  params.set('limit', String(query.limit))
  if (query.beforeId && query.beforeId > 0) params.set('beforeId', String(query.beforeId))
  const eventType = String(query.eventType || '').trim()
  if (eventType) params.set('eventType', eventType)
  return params.toString()
}

/** 归一化审计分页游标：非法/负数一律视为没有下一页。 */
export function auditNextBeforeId(page: AuditPageLike | null | undefined): number {
  const next = page?.nextBeforeId
  if (typeof next !== 'number' || !Number.isFinite(next) || next <= 0) return 0
  return next
}

const AUDIT_EVENT_LABELS: Record<string, string> = {
  'provider.push': '模型配置下发',
  'turn.prompt': '调试提示',
  'turn.event': '回话事件',
  'node.hello': '节点上线',
  'node.bye': '节点下线',
  'token.rotate': '令牌轮换',
  'token.revoke': '令牌吊销',
  'bot.assign': 'bot 指派',
  'bot.release': 'bot 释放',
}

/** 审计事件类型的中文标签；未知类型原样显示，便于排查。 */
export function auditEventLabel(eventType: string): string {
  const key = String(eventType || '').trim()
  return AUDIT_EVENT_LABELS[key] || key
}

/** 审计事件过滤下拉选项（后端已落库的类型）。 */
export const AUDIT_EVENT_OPTIONS: { value: string; label: string }[] = [
  { value: '', label: '全部事件' },
  { value: 'provider.push', label: '模型配置下发' },
  { value: 'turn.prompt', label: '调试提示' },
  { value: 'turn.event', label: '回话事件' },
  { value: 'node.hello', label: '节点上线' },
  { value: 'node.bye', label: '节点下线' },
  { value: 'token.rotate', label: '令牌轮换' },
  { value: 'bot.assign', label: 'bot 指派' },
]

/** 详情展示：脱敏后的单行 JSON，过长截断（后端已脱敏，这里只控制宽度）。 */
export function auditDetailText(detail: Record<string, unknown> | null | undefined): string {
  if (!detail || typeof detail !== 'object') return ''
  let text = ''
  try {
    const keys = Object.keys(detail).sort()
    text = JSON.stringify(detail, keys)
  } catch {
    text = '{}'
  }
  if (!text) return '{}'
  return text.length > 256 ? text.slice(0, 256) + '…' : text
}

export type NodeStatusView = { label: string; tone: 'ok' | 'warn' | 'muted'; hint: string }

/** 节点状态文案：离线时明确给出下一步（重新执行安装命令 / 等待重连）。 */
export function nodeStatusView(node: NodeStatusLike): NodeStatusView {
  if (node.online) return { label: '在线', tone: 'ok', hint: '' }
  if (String(node.status || '').trim() === 'online') {
    return { label: '离线', tone: 'warn', hint: '网关仍记录为在线，但连接已断开；请等待重连或重启本机 runtime。' }
  }
  return {
    label: '离线',
    tone: 'muted',
    hint: '节点没有连上网关：请在本机重新执行「添加本机」得到的安装命令。',
  }
}

/** 节点离线但有 bot 归属时，提示可以改派到在线节点（避免 bot 停摆）。 */
export function offlineReassignHint(node: NodeStatusLike): string {
  if (node.online) return ''
  const count = Number(node.assignedBotCount || 0)
  if (count <= 0) return ''
  return `该节点离线，名下 ${count} 个 bot 暂时无法执行；可改派到在线节点以恢复工作。`
}

export type NodeCandidate = { nodeId: string; name: string; online?: boolean }

/** 改派候选：只要在线节点，并排除当前节点自身。 */
export function selectOfflineCandidates<T extends NodeCandidate>(nodes: T[], excludeNodeId: string): T[] {
  const skip = String(excludeNodeId || '').trim()
  return nodes.filter((node) => node.online === true && node.nodeId !== skip)
}

/** 打开一次性明文令牌弹层：明文只进内存，closeTokenReveal 后清空。 */
export function openTokenReveal(info: TokenInfo, plaintext: string): TokenRevealState {
  return {
    nodeId: String(info.nodeId || ''),
    tokenPrefix: String(info.tokenPrefix || ''),
    plaintext: String(plaintext || ''),
    copied: false,
  }
}

export function markTokenCopied(state: TokenRevealState): TokenRevealState {
  return { ...state, copied: true }
}

export function closeTokenReveal(state: TokenRevealState): TokenRevealState {
  return { ...state, plaintext: '', copied: false }
}

/** 弹层正文：窗口关闭后不再回显任何明文片段。 */
export function revealTokenText(state: TokenRevealState): string {
  if (!state.plaintext) return '令牌窗口已关闭；需要新令牌请重新生成。'
  const copied = state.copied ? '已复制。' : '请立即复制保存，关闭后不会再显示。'
  return `令牌只显示这一次，${copied}\n\n${state.plaintext}`
}

/** 把异常转成可操作中文（网络不可达给排查方向，其余保留服务端文案）。 */
export function userFacingNodeError(err: unknown): string {
  if (err instanceof Error) {
    const message = err.message.trim()
    if (/failed to fetch|load failed|networkerror|fetch failed|network request failed/i.test(message)) {
      return '无法连接网关：请确认网关进程在运行、网络可达，然后重试。'
    }
    if (message) return message
  }
  const text = String(err ?? '').trim()
  return text || '操作失败，请稍后重试。'
}
