import { afterEach, describe, expect, it } from 'bun:test'
import {
  createLLMProvider,
  deleteLLMProvider,
  getLLMStatus,
  listLLMProviders,
  testLLMProvider,
  updateLLMProvider,
} from './api'
import {
  PROVIDER_PRESETS,
  applyProviderPreset,
  encryptionStatusView,
  emptyProviderForm,
  isModelSettingsPath,
  providerKeyLabel,
  providerMeta,
  statusView,
  validateProviderForm,
} from './modelSettings'

const realFetch = globalThis.fetch
const g = globalThis as { window?: unknown }
const realWindow = g.window

afterEach(() => {
  globalThis.fetch = realFetch
  g.window = realWindow
})

function mockFetch(payload: unknown, status = 200) {
  const calls: { url: string; init?: RequestInit }[] = []
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init })
    return new Response(JSON.stringify(payload), { status, headers: { 'content-type': 'application/json' } })
  }) as typeof fetch
  return calls
}

describe('llm config api client', () => {
  it('loads providers and status', async () => {
    g.window = { __AUTOAI_API_ORIGIN__: 'https://host.test' }
    let calls = mockFetch({
      ok: true,
      data: [{ id: 'p1', name: 'OpenAI', protocol: 'openai', model: 'm', baseUrl: 'https://api.test/v1', isDefault: true, hasApiKey: true, hasAuthToken: false }],
      total: 1,
    })
    const providers = await listLLMProviders()
    expect(providers).toHaveLength(1)
    expect(providers[0]?.id).toBe('p1')
    expect(calls[0]?.url).toBe('https://host.test/api/llm/providers')

    calls = mockFetch({
      ok: true,
      data: {
        configured: true, source: 'db', count: 1, provider: providers[0],
        encryption: { enabled: true, keyVersion: 1, plaintextCompatible: false },
      },
    })
    const status = await getLLMStatus()
    expect(status.source).toBe('db')
    expect(status.configured).toBe(true)
    expect(status.encryption?.enabled).toBe(true)
    expect(status.encryption?.keyVersion).toBe(1)
    expect(status.encryption?.plaintextCompatible).toBe(false)
    expect(calls[0]?.url).toBe('https://host.test/api/llm/status')
  })

  it('sends create/update/delete and test requests', async () => {
    g.window = { __AUTOAI_API_ORIGIN__: 'https://host.test' }
    let calls = mockFetch({ ok: true, data: { id: 'new', name: 'n' } }, 201)
    await createLLMProvider({ name: 'n', protocol: 'openai', baseUrl: 'https://api.test/v1', model: 'm', apiKey: 'secret' })
    expect(calls[0]?.url).toBe('https://host.test/api/llm/providers')
    expect(calls[0]?.init?.method).toBe('POST')
    expect(String(calls[0]?.init?.body)).toContain('"apiKey":"secret"')

    calls = mockFetch({ ok: true, data: { id: 'new' } })
    await updateLLMProvider('new', { name: 'n', protocol: 'openai', baseUrl: '', model: 'm' })
    expect(calls[0]?.url).toBe('https://host.test/api/llm/providers/new')
    expect(calls[0]?.init?.method).toBe('PUT')

    calls = mockFetch({ ok: true, data: { ok: false, status: 0, latencyMs: 3, message: 'connection refused' } })
    const probe = await testLLMProvider('new')
    expect(probe.ok).toBe(false)
    expect(probe.latencyMs).toBe(3)

    calls = mockFetch({ ok: true })
    await deleteLLMProvider('new')
    expect(calls[0]?.init?.method).toBe('DELETE')
  })
})

describe('model settings helpers', () => {
  it('validates required fields and base URLs', () => {
    const form = emptyProviderForm()
    expect(validateProviderForm(form)).toContain('名称')
    form.name = 'OpenAI'
    form.model = 'm'
    expect(validateProviderForm(form)).toContain('Base URL')
    form.protocol = 'cursor'
    expect(validateProviderForm(form)).toBe('')
    form.protocol = 'openai'
    form.baseUrl = 'not a url'
    expect(validateProviderForm(form)).toContain('Base URL')
    form.baseUrl = 'https://api.test/v1'
    expect(validateProviderForm(form)).toBe('')
  })

  it('renders source-dependent status text without any key', () => {
    const provider = { id: 'p', name: 'OpenAI', protocol: 'openai', baseUrl: 'https://api.test/v1', model: 'm', isDefault: true, hasApiKey: true, hasAuthToken: false }
    expect(statusView({ configured: true, source: 'db', provider, count: 1 }).title).toContain('OpenAI')
    expect(statusView({ configured: true, source: 'env', provider, count: 0 }).detail).toContain('无需重启')
    expect(statusView({ configured: false, source: 'none', count: 0 }).title).toContain('尚未配置')
    expect(providerKeyLabel(provider)).toBe('API Key 已保存 · Auth Token 未设置')
    expect(providerMeta(provider)).toContain('https://api.test/v1')
    expect(JSON.stringify(statusView({ configured: true, source: 'db', provider, count: 1 }))).not.toContain('secret')
    expect(isModelSettingsPath('/settings/models')).toBe(true)
    expect(isModelSettingsPath('/settings/models/')).toBe(true)
    expect(isModelSettingsPath('/')).toBe(false)
  })

  it('renders readable encryption state in the status card', () => {
    const base = { configured: true, source: 'env' as const, count: 0 }
    const enabled = encryptionStatusView({ ...base, encryption: { enabled: true, keyVersion: 1, plaintextCompatible: false } })
    expect(enabled.tone).toBe('ok')
    expect(enabled.label).toContain('密钥已加密存储')
    expect(enabled.label).toContain('v1')

    const enabledNoVersion = encryptionStatusView({ ...base, encryption: { enabled: true, keyVersion: null, plaintextCompatible: false } })
    expect(enabledNoVersion.tone).toBe('ok')
    expect(enabledNoVersion.label).toBe('密钥已加密存储（AES-256-GCM）')

    const plaintext = encryptionStatusView({ ...base, encryption: { enabled: false, keyVersion: null, plaintextCompatible: true } })
    expect(plaintext.tone).toBe('warn')
    expect(plaintext.label).toContain('未配置主密钥')
    expect(plaintext.label).toContain('明文兼容模式')

    const unknown = encryptionStatusView({ ...base, encryption: { enabled: false, keyVersion: null, plaintextCompatible: false } })
    expect(unknown.tone).toBe('muted')
    expect(unknown.label).toContain('无法读取加密状态')

    expect(encryptionStatusView({ ...base }).label).toBe('')
    expect(encryptionStatusView(null).label).toBe('')

    // The helper never accepts or emits key/ciphertext material.
    const text = [enabled.label, enabledNoVersion.label, plaintext.label, unknown.label].join(' ')
    expect(text).not.toContain('sk-')
    expect(text).not.toContain('enc:v1:')
  })

  it('applies provider presets without touching name or secrets', () => {
    const base = {
      ...emptyProviderForm(),
      name: 'My Provider',
      apiKey: 'sk-user-typed',
      authToken: 'tok-user-typed',
      clearApiKey: true,
    }
    const pick = (id: string) => applyProviderPreset(base, PROVIDER_PRESETS.find((p) => p.id === id)!)

    const deepseek = pick('deepseek')
    expect(deepseek.protocol).toBe('openai')
    expect(deepseek.baseUrl).toBe('https://api.deepseek.com/v1')
    expect(deepseek.model).toBe('deepseek-chat')
    // Presets only fill protocol/baseUrl/model; name, keys and clear flags stay untouched.
    expect(deepseek.name).toBe('My Provider')
    expect(deepseek.apiKey).toBe('sk-user-typed')
    expect(deepseek.authToken).toBe('tok-user-typed')
    expect(deepseek.clearApiKey).toBe(true)

    const anthropic = pick('anthropic')
    expect(anthropic.protocol).toBe('anthropic')
    expect(anthropic.baseUrl).toBe('https://api.anthropic.com')
    expect(anthropic.model).toContain('claude')

    const openai = pick('openai')
    expect(openai.protocol).toBe('openai')
    expect(openai.baseUrl).toBe('https://api.openai.com/v1')

        const custom = pick('custom')
    expect(custom.protocol).toBe('openai')
    expect(custom.baseUrl).toBe('')
    expect(custom.model).toBe('')
    expect(custom.name).toBe('My Provider')

    // R15 / O6b：Ollama / vLLM 预设只给协议、本机默认地址与示例模型名。
    const ollama = pick('ollama')
    expect(ollama.protocol).toBe('openai')
    expect(ollama.baseUrl).toBe('http://127.0.0.1:11434/v1')
    expect(ollama.model).toBe('qwen2.5:7b')
    expect(ollama.name).toBe('My Provider')
    const vllm = pick('vllm')
    expect(vllm.protocol).toBe('openai')
    expect(vllm.baseUrl).toBe('http://127.0.0.1:8000/v1')
    expect(vllm.model).toBe('Qwen/Qwen2.5-7B-Instruct')

    expect(PROVIDER_PRESETS.map((p) => p.label)).toEqual(['OpenAI 兼容', 'DeepSeek', 'Anthropic', 'Ollama（本地）', 'vLLM（本地）', '自定义'])
    expect(JSON.stringify(PROVIDER_PRESETS)).not.toContain('sk-')
    expect(JSON.stringify(PROVIDER_PRESETS)).not.toContain('apiKey')
    expect(JSON.stringify(PROVIDER_PRESETS)).not.toContain('authToken')
  })
})
