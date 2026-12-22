/**
 * O5d / R20：审批 UI 强化的纯逻辑（风险分级、参数脱敏、阶段状态机、倒计时）。
 *
 * 拆成不依赖 React/DOM 的纯函数，便于 bun test 用固定 `now` 夹具覆盖：
 * - 风险级别中文说明（低/中/高 + 提示），点「允许」前知道代价；
 * - 参数摘要脱敏：沿用 runtime 侧思路，隐藏密钥类字段/值，且对 `memory_*` 隐藏记忆正文；
 * - 应答阶段：等待中 → 已允许 / 已拒绝 / 已超时，`beginPermissionResponse` 防重复提交；
 * - 相对时间：`expiresAt`（RFC3339）→ 剩余毫秒与中文倒计时文案。
 */

export type PermissionRiskLevel = 'low' | 'medium' | 'high'

export type PermissionRisk = {
  level: PermissionRiskLevel
  /** 中文级别标签：低风险 / 中风险 / 高风险 */
  label: string
  /** 中文说明：为什么是这个级别、允许前要看什么 */
  hint: string
}

const RISK_LOW: PermissionRisk = {
  level: 'low',
  label: '低风险',
  hint: '只读操作：不会修改文件或执行命令，但仍可能读取工作区内容。',
}

const RISK_MEDIUM: PermissionRisk = {
  level: 'medium',
  label: '中风险',
  hint: '会写入或修改数据（文件/记忆等）：请先确认目标路径与内容，再决定是否允许。',
}

const RISK_HIGH: PermissionRisk = {
  level: 'high',
  label: '高风险',
  hint: '可执行命令或改动系统状态：可能读写宿主文件、访问网络或删除数据；请逐项核对工具名与参数。',
}

const HIGH_RISK_TOOL = /^(exec|bash|shell|sh|terminal|run_command|command|process|powershell)$/i
const MEDIUM_RISK_TOOL =
  /^(write_file|edit|edit_file|multiedit|apply_patch|patch|delete|delete_file|remove|move|rename|upload|memory_add|memory_forget|memory_write|memory_edit|create_file)$/i
const LOW_RISK_TOOL =
  /^(read_file|read|list_dir|ls|glob|grep|stat|find|search|memory_search|memory_read|memory_list|get)/i

/** 按工具名给出中文风险分级；未知工具按中风险并明确说明。 */
export function classifyPermissionRisk(toolName: string, _input?: unknown): PermissionRisk {
  const name = String(toolName || '').trim()
  if (HIGH_RISK_TOOL.test(name)) return RISK_HIGH
  if (MEDIUM_RISK_TOOL.test(name)) return RISK_MEDIUM
  if (LOW_RISK_TOOL.test(name)) return RISK_LOW
  return {
    level: 'medium',
    label: '中风险',
    hint: `未识别的工具「${name || '工具'}」：可能修改数据或调用外部能力，请确认参数后再允许。`,
  }
}

const DOCKER_RUN_HINT = /^(exec|bash|shell|sh|terminal|run_command|command|process)$/i

/** 敏感字段名：命中即整值替换，不展示原文。 */
const SECRET_KEY =
  /(token|secret|password|passwd|pwd|api[-_]?key|apikey|authorization|cookie|credential|private[-_]?key|passphrase|access[-_]?key|session[-_]?key|bearer)/i

/** 记忆正文类字段：只对 memory_* 工具隐藏（避免把长期记忆正文暴露在确认卡片上）。 */
const MEMORY_BODY_KEY = /^(content|text|body|value|memory|note|summary|entry|data)$/i

/** 敏感值模式：命中即脱敏（用于非敏感字段名下的意外泄露）。 */
const SECRET_VALUE_PATTERNS: RegExp[] = [
  /sk-[A-Za-z0-9_-]{4,}/g,
  /Bearer\s+[A-Za-z0-9._~+/=-]+/gi,
  /enc:v1:[A-Za-z0-9+/=_-]+/g,
  /-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----/g,
  /(ghp_[A-Za-z0-9]{10,}|github_pat_[A-Za-z0-9_]{10,})/g,
  /eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{6,}/g,
]

const REDACTED = '「已脱敏」'
const MEMORY_REDACTED = '「记忆正文已省略」'
const MAX_SUMMARY_CHARS = 600

function redactString(value: string): string {
  let out = value
  for (const re of SECRET_VALUE_PATTERNS) out = out.replace(re, REDACTED)
  return out.length > MAX_SUMMARY_CHARS ? out.slice(0, MAX_SUMMARY_CHARS) + '…' : out
}

function isMemoryTool(toolName: string): boolean {
  return /^memory_/i.test(String(toolName || '').trim())
}

function redactValue(toolName: string, value: unknown, depth: number): unknown {
  if (depth > 6) return '「层级过深已省略」'
  if (value == null) return value
  if (typeof value === 'string') return redactString(value)
  if (typeof value === 'number' || typeof value === 'boolean') return value
  if (Array.isArray(value)) return value.map((item) => redactValue(toolName, item, depth + 1))
  if (typeof value === 'object') {
    const out: Record<string, unknown> = {}
    for (const [key, val] of Object.entries(value as Record<string, unknown>)) {
      if (SECRET_KEY.test(key)) {
        out[key] = REDACTED
      } else if (isMemoryTool(toolName) && MEMORY_BODY_KEY.test(key)) {
        out[key] = MEMORY_REDACTED
      } else {
        out[key] = redactValue(toolName, val, depth + 1)
      }
    }
    return out
  }
  return String(value)
}

/**
 * 审批卡片的参数摘要：脱敏 + 截断。
 *
 * - 密钥字段（token/secret/password/apiKey/authorization…）值替换为「已脱敏」；
 * - 字符串中出现的 `sk-…` / `Bearer …` / `enc:v1:…` 等模式也脱敏；
 * - `memory_*` 工具隐藏 `content/text/body/...` 记忆正文（显示「记忆正文已省略」）。
 */
export function redactPermissionSummary(toolName: string, input: unknown): string {
  if (input == null) return ''
  try {
    const safe = redactValue(toolName, input, 0)
    const text = JSON.stringify(safe, null, 2)
    if (text.length <= 800) return text
    return text.slice(0, 800) + '…'
  } catch {
    return redactString(String(input))
  }
}

/** 为 exec 类工具把 argv 压成一行可读命令（仍走脱敏）。 */
export function permissionSummaryText(toolName: string, input: unknown): string {
  if (input && typeof input === 'object' && !Array.isArray(input)) {
    const argv = (input as Record<string, unknown>).argv
    if (Array.isArray(argv) && argv.length > 0 && DOCKER_RUN_HINT.test(String(toolName || '').trim())) {
      const line = argv
        .map((part) => {
          const s = String(part ?? '')
          return /\s/.test(s) ? JSON.stringify(s) : s
        })
        .join(' ')
      const safeLine = redactString(line)
      const rest = Object.fromEntries(
        Object.entries(input as Record<string, unknown>).filter(([k]) => k !== 'argv'),
      )
      const extra = Object.keys(rest).length > 0 ? '\n' + JSON.stringify(redactValue(toolName, rest, 0), null, 2) : ''
      return `$ ${safeLine}${extra}`
    }
  }
  return redactPermissionSummary(toolName, input)
}

// ---------- 应答阶段状态机 ----------

export type PermissionApprovalPhase = 'waiting' | 'allowed' | 'denied' | 'timeout'

export type PermissionApprovalState = {
  requestId: string
  phase: PermissionApprovalPhase
  /** 已接受点击、应答回传中；用于防重复提交 */
  submitting: boolean
  /** 距超时的剩余毫秒；无 expiresAt 或已解析失败为 null */
  remainingMs: number | null
}

/** 解析 `expiresAt`（RFC3339 / 毫秒时间戳字符串），失败返回 null。 */
export function parsePermissionExpiresAt(expiresAt?: string | number | null): number | null {
  if (expiresAt == null) return null
  if (typeof expiresAt === 'number') return Number.isFinite(expiresAt) ? expiresAt : null
  const raw = String(expiresAt).trim()
  if (!raw) return null
  if (/^\d+$/.test(raw)) {
    const n = Number(raw)
    // 10 位按秒、13 位按毫秒。
    return raw.length <= 10 ? n * 1000 : n
  }
  const ms = Date.parse(raw)
  return Number.isFinite(ms) ? ms : null
}

export function permissionRemainingMs(
  expiresAt: string | number | null | undefined,
  nowMs: number,
): number | null {
  const end = parsePermissionExpiresAt(expiresAt)
  if (end == null) return null
  return Math.max(0, end - nowMs)
}

/** 中文相对时间：`45 秒` / `1 分 05 秒` / 无期限返回空串。 */
export function formatPermissionRemaining(ms: number | null): string {
  if (ms == null) return ''
  if (ms <= 0) return '已超时'
  const totalSec = Math.ceil(ms / 1000)
  if (totalSec < 60) return `${totalSec} 秒`
  const min = Math.floor(totalSec / 60)
  const sec = totalSec % 60
  return `${min} 分 ${String(sec).padStart(2, '0')} 秒`
}

export function permissionPhaseLabel(phase: PermissionApprovalPhase): string {
  switch (phase) {
    case 'allowed':
      return '已允许'
    case 'denied':
      return '已拒绝'
    case 'timeout':
      return '已超时'
    case 'waiting':
    default:
      return '等待确认'
  }
}

/** 阶段 + 倒计时的中文状态提示（进入 `role=status`）。 */
export function permissionPhaseHint(
  state: PermissionApprovalState,
  phase: PermissionApprovalPhase = state.phase,
): string {
  switch (state.phase) {
    case 'allowed':
      return '已允许：正在回传应答，按钮已锁定，请勿重复点击。'
    case 'denied':
      return '已拒绝：正在回传应答，按钮已锁定，请勿重复点击。'
    case 'timeout':
      return '已超时：未在时限内确认，本次请求按拒绝处理；如仍需执行请让助手重试。'
    case 'waiting':
    default: {
      if (phase !== 'waiting') return permissionPhaseLabel(phase)
      const remain = formatPermissionRemaining(state.remainingMs)
      if (state.remainingMs == null) return '等待确认：请选择「允许」或「拒绝」。'
      return remain === '已超时'
        ? '等待确认：已到时限，即将自动拒绝。'
        : `等待确认：剩余 ${remain}，超时后自动拒绝。`
    }
  }
}

export function initialApprovalState(
  requestId: string,
  expiresAt?: string | number | null,
  nowMs: number = Date.now(),
): PermissionApprovalState {
  const remainingMs = permissionRemainingMs(expiresAt, nowMs)
  return {
    requestId: String(requestId || ''),
    phase: remainingMs != null && remainingMs <= 0 ? 'timeout' : 'waiting',
    submitting: false,
    remainingMs,
  }
}

/** 仅在「等待确认且未提交」时接受点击，返回新状态；否则 accepted=false（防重复提交）。 */
export function beginPermissionResponse(
  state: PermissionApprovalState,
  behavior: 'allow' | 'deny',
): { state: PermissionApprovalState; accepted: boolean } {
  if (state.phase !== 'waiting' || state.submitting) {
    return { state, accepted: false }
  }
  return {
    state: {
      ...state,
      phase: behavior === 'allow' ? 'allowed' : 'denied',
      submitting: true,
    },
    accepted: true,
  }
}

/** 倒计时 tick：刷新剩余时间，到 0 时进入 `timeout`（已决定的状态不再改变）。 */
export function tickPermission(
  state: PermissionApprovalState,
  expiresAt: string | number | null | undefined,
  nowMs: number,
): PermissionApprovalState {
  if (state.phase !== 'waiting') return state
  const remainingMs = permissionRemainingMs(expiresAt, nowMs)
  if (remainingMs != null && remainingMs <= 0) {
    return { ...state, phase: 'timeout', remainingMs: 0 }
  }
  if (remainingMs === state.remainingMs) return state
  return { ...state, remainingMs }
}

/** 供宿主判断是否还能响应（按钮 disabled / 键盘守卫）。 */
export function canRespondPermission(state: PermissionApprovalState): boolean {
  return state.phase === 'waiting' && !state.submitting
}
