import { describe, expect, it } from 'bun:test'
import type { LLMProvider } from './api'
import { PROVIDER_PRESETS, applyProviderPreset, defaultProviderHint, emptyProviderForm, providerDeleteView } from './modelSettings'

function provider(overrides: Partial<LLMProvider> = {}): LLMProvider {
  return {
    id: 'p1',
    name: '主模型',
    protocol: 'openai',
    baseUrl: 'https://api.openai.com/v1',
    model: 'gpt-4o-mini',
    hasApiKey: true,
    hasAuthToken: false,
    isDefault: false,
    createdAt: '2026-12-19T00:00:00Z',
    updatedAt: '2026-12-19T00:00:00Z',
    ...overrides,
  }
}

describe('providerDeleteView', () => {
  it('blocks deleting the default provider while others exist and tells how to proceed', () => {
    const view = providerDeleteView(provider({ isDefault: true }), 2)
    expect(view.blocked).toBe(true)
    expect(view.title).toContain('不能直接删除')
    // 可操作文案：先设为默认，而不是裸 400
    expect(view.message).toContain('设为默认')
    expect(view.message).toContain('主模型')
  })

  it('allows deleting the only default provider but warns that no default remains', () => {
    const view = providerDeleteView(provider({ isDefault: true }), 1)
    expect(view.blocked).toBe(false)
    expect(view.title).toBe('删除唯一默认模型')
    expect(view.message).toContain('没有默认模型')
    expect(view.message).toContain('LLM_*')
  })

  it('keeps the plain confirmation for non-default providers', () => {
    const view = providerDeleteView(provider(), 3)
    expect(view.blocked).toBe(false)
    expect(view.title).toBe('删除模型服务商')
    expect(view.message).toContain('不可撤销')
  })

  it('falls back to the model name when the provider has no display name', () => {
    const view = providerDeleteView(provider({ name: '', model: 'qwen-plus' }), 1)
    expect(view.message).toContain('qwen-plus')
  })
})

describe('defaultProviderHint', () => {
  it('is empty for non-default providers', () => {
    expect(defaultProviderHint(provider(), 2)).toBe('')
  })

  it('points at switching the default first when several providers exist', () => {
    const hint = defaultProviderHint(provider({ isDefault: true }), 2)
    expect(hint).toContain('当前默认')
    expect(hint).toContain('设为默认')
  })

  it('warns about ending up with no default for the only provider', () => {
    const hint = defaultProviderHint(provider({ isDefault: true }), 1)
    expect(hint).toContain('唯一')
    expect(hint).toContain('没有默认模型')
  })
})


describe('local model presets (Ollama / vLLM)', () => {
  it('offers Ollama and vLLM presets with the documented localhost base URLs', () => {
    const ollama = PROVIDER_PRESETS.find((p) => p.id === 'ollama')
    expect(ollama).toBeDefined()
    expect(ollama?.label).toContain('Ollama')
    expect(ollama?.protocol).toBe('openai')
    expect(ollama?.baseUrl).toBe('http://127.0.0.1:11434/v1')
    expect(ollama?.model).toBe('qwen2.5:7b')

    const vllm = PROVIDER_PRESETS.find((p) => p.id === 'vllm')
    expect(vllm).toBeDefined()
    expect(vllm?.label).toContain('vLLM')
    expect(vllm?.protocol).toBe('openai')
    expect(vllm?.baseUrl).toBe('http://127.0.0.1:8000/v1')
    expect(vllm?.model).toBe('Qwen/Qwen2.5-7B-Instruct')

    // 预设只含协议/Base URL/建议模型名，不携带任何密钥字段或 sk- 值。
    for (const preset of PROVIDER_PRESETS) {
      expect(Object.keys(preset).sort()).toEqual(['baseUrl', 'id', 'label', 'model', 'protocol'])
      expect(JSON.stringify(preset)).not.toContain('sk-')
    }
  })

  it('applyProviderPreset fills baseUrl/model/protocol and keeps user-entered keys', () => {
    const form = { ...emptyProviderForm(), name: 'local', apiKey: 'ollama', authToken: 'tok' }
    const applied = applyProviderPreset(form, PROVIDER_PRESETS.find((p) => p.id === 'ollama')!)
    expect(applied.baseUrl).toBe('http://127.0.0.1:11434/v1')
    expect(applied.model).toBe('qwen2.5:7b')
    expect(applied.protocol).toBe('openai')
    expect(applied.apiKey).toBe('ollama')
    expect(applied.authToken).toBe('tok')
    expect(applied.name).toBe('local')
  })
})
