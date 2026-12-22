import type { LLMProvider, LLMStatus } from './api'

export const LLM_PROTOCOLS = ['openai', 'anthropic', 'cursor', 'realtime'] as const

export type ProviderForm = {
  name: string
  protocol: string
  baseUrl: string
  model: string
  apiKey: string
  authToken: string
  clearApiKey: boolean
  clearAuthToken: boolean
}

export type ProviderPreset = {
  id: string
  label: string
  protocol: string
  baseUrl: string
  model: string
}

/**
 * 「添加服务商」的常见服务商快捷预设：只包含协议 / Base URL / 建议模型名。
 * 不包含任何 API Key、Auth Token，也不会自动保存。
 *
 * Ollama / vLLM 预设使用本机默认端口与 OpenAI 兼容路径；本地服务通常忽略鉴权，
 * 但网关要求默认服务商有非空 API Key/Auth Token，用户可填任意占位值（如 `ollama`），
 * 文档见 docs/llm-config.md「Ollama / vLLM 三步接入」。
 */
export const PROVIDER_PRESETS: ProviderPreset[] = [
  { id: 'openai', label: 'OpenAI 兼容', protocol: 'openai', baseUrl: 'https://api.openai.com/v1', model: 'gpt-4o-mini' },
  { id: 'deepseek', label: 'DeepSeek', protocol: 'openai', baseUrl: 'https://api.deepseek.com/v1', model: 'deepseek-chat' },
  { id: 'anthropic', label: 'Anthropic', protocol: 'anthropic', baseUrl: 'https://api.anthropic.com', model: 'claude-3-5-sonnet-latest' },
  { id: 'ollama', label: 'Ollama（本地）', protocol: 'openai', baseUrl: 'http://127.0.0.1:11434/v1', model: 'qwen2.5:7b' },
  { id: 'vllm', label: 'vLLM（本地）', protocol: 'openai', baseUrl: 'http://127.0.0.1:8000/v1', model: 'Qwen/Qwen2.5-7B-Instruct' },
  { id: 'custom', label: '自定义', protocol: 'openai', baseUrl: '', model: '' },
]

/** 应用预设：只填充 protocol / baseUrl / model；名称与密钥保持不变，用户仍可继续修改。 */
export function applyProviderPreset(form: ProviderForm, preset: ProviderPreset): ProviderForm {
  return {
    ...form,
    protocol: preset.protocol,
    baseUrl: preset.baseUrl,
    model: preset.model,
  }
}

export function emptyProviderForm(): ProviderForm {
  return {
    name: '',
    protocol: 'openai',
    baseUrl: '',
    model: '',
    apiKey: '',
    authToken: '',
    clearApiKey: false,
    clearAuthToken: false,
  }
}

function isURL(value: string): boolean {
  try {
    const parsed = new URL(value)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' || parsed.protocol === 'ws:' || parsed.protocol === 'wss:'
  } catch {
    return false
  }
}

/** 表单本地校验；服务端仍会返回最终错误。 */
/**
 * 模型设置页（加载 / 保存 / 设为默认 / 删除 / 连通性测试）的失败文案：
 * - 网络不可达：给排查方向，不把英文 Failed to fetch 直接甩给用户；
 * - 登录过期：提示刷新重新登录；
 * - 服务端已给出可读 message（含表单校验）：原样保留。
 */
export function modelSettingsErrorMessage(err: unknown): string {
  const message = err instanceof Error ? err.message.trim() : String(err ?? '').trim()
  if (/未登录|401|unauthorized/i.test(message)) return '登录状态已失效，请刷新页面重新登录'
  if (/failed to fetch|load failed|networkerror|fetch failed|network request failed/i.test(message)) {
    return '无法连接网关：请确认网关进程在运行、网络可达，然后重试。'
  }
  return message || '请求失败，请稍后重试'
}

export function validateProviderForm(form: ProviderForm): string {
  if (!form.name.trim()) return '请填写名称'
  if (!LLM_PROTOCOLS.includes(form.protocol as (typeof LLM_PROTOCOLS)[number])) return '请选择有效的协议'
  if (!form.model.trim()) return '请填写模型名'
  if (form.protocol !== 'cursor' && !form.baseUrl.trim()) return '该协议需要填写 Base URL'
  if (form.baseUrl.trim() && !isURL(form.baseUrl.trim())) return 'Base URL 需要以 http(s):// 或 ws(s):// 开头'
  return ''
}

/** 状态卡文案：来源、默认服务商与是否热生效。 */
export function statusView(status: LLMStatus | null): { title: string; detail: string; tone: 'ok' | 'warn' | 'muted' } {
  if (!status) return { title: '正在读取模型状态…', detail: '', tone: 'muted' }
  if (status.source === 'db' && status.provider) {
    const p = status.provider
    return {
      title: `当前默认：${p.name || p.model}`,
      detail: `${p.protocol} · ${p.model}${p.baseUrl ? ` · ${p.baseUrl}` : ''}（来自设置页，修改后立即生效）`,
      tone: 'ok',
    }
  }
  if (status.source === 'env' && status.provider) {
    const p = status.provider
    return {
      title: '当前默认来自环境变量 LLM_*',
      detail: `${p.protocol} · ${p.model}。在下方添加服务商并设为默认即可覆盖，无需重启网关。`,
      tone: 'warn',
    }
  }
  return {
    title: '尚未配置默认模型',
    detail: '添加一个服务商并设为默认，或设置网关环境变量 LLM_* 后重启。',
    tone: 'muted',
  }
}

export type EncryptionView = { label: string; tone: 'ok' | 'warn' | 'muted' }

/** 状态卡加密状态文案：只描述配置形态，绝不展示密钥或密文。 */
export function encryptionStatusView(status: LLMStatus | null): EncryptionView {
  const enc = status?.encryption
  if (!enc) return { label: '', tone: 'muted' }
  if (enc.enabled) {
    const version = typeof enc.keyVersion === 'number' ? ` · 主密钥版本 v${enc.keyVersion}` : ''
    return { label: `密钥已加密存储（AES-256-GCM${version}）`, tone: 'ok' }
  }
  if (enc.plaintextCompatible) {
    return { label: '未配置主密钥，密钥以明文兼容模式存储', tone: 'warn' }
  }
  return { label: '无法读取加密状态，请检查主密钥配置', tone: 'muted' }
}

/** 列表中每个服务商的密钥状态文案（永远不展示明文）。 */
export function providerKeyLabel(p: LLMProvider): string {
  const key = p.hasApiKey ? 'API Key 已保存' : 'API Key 未设置'
  const token = p.hasAuthToken ? 'Auth Token 已保存' : 'Auth Token 未设置'
  return `${key} · ${token}`
}

export function providerMeta(p: LLMProvider): string {
  const base = p.baseUrl ? ` · ${p.baseUrl}` : ''
  return `${p.protocol} · ${p.model}${base}`
}

export type ProviderDeleteView = { title: string; message: string; blocked: boolean }

/**
 * 删除服务商的文案：
 * - 还有其它服务商时的默认项：不发请求，直接给「先设为默认」的可操作提示（服务端也会拒绝）。
 * - 唯一服务商（无论是否默认）：允许删除，但先说明删完就没有默认模型。
 */
export function providerDeleteView(p: LLMProvider, total: number): ProviderDeleteView {
  const name = p.name || p.model
  if (p.isDefault && total > 1) {
    return {
      title: '默认服务商不能直接删除',
      message: `「${name}」是当前默认模型。请先把其它服务商「设为默认」，再删除它。`,
      blocked: true,
    }
  }
  if (p.isDefault) {
    return {
      title: '删除唯一默认模型',
      message: `删除「${name}」后将没有默认模型，需要重新添加服务商或配置 LLM_* 环境变量。确认删除？`,
      blocked: false,
    }
  }
  return {
    title: '删除模型服务商',
    message: `删除「${name}」？该操作不可撤销。`,
    blocked: false,
  }
}

/** 列表里默认项的操作提示：多个服务商时提示先切换默认，唯一时提示删完会没有默认模型。 */
export function defaultProviderHint(p: LLMProvider, total: number): string {
  if (!p.isDefault) return ''
  if (total > 1) return '当前默认模型；如需删除，请先把其它服务商设为默认。'
  return '当前默认模型（唯一）：删除后将没有默认模型。'
}

/** 深链 /settings/models：直接打开独立模型设置弹窗。 */
export function isModelSettingsPath(pathname: string): boolean {
  const normalized = String(pathname || '').replace(/\/+$/, '')
  return normalized === '/settings/models'
}
