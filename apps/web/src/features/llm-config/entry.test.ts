import { describe, expect, it } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { LOCAL_INSTALL_SAFETY_NOTE, OnboardingCard } from './OnboardingCard'
import { EncryptionStatusNote } from './EncryptionStatusNote'
import { ProviderPresets } from './ProviderPresets'
import { LOCAL_LOGIN_NOTICE_TEXT, LocalLoginNotice } from '../plugin-host/LocalLoginNotice'

describe('first-run onboarding entry', () => {
  it('renders the three steps and direct actions', () => {
    const html = renderToStaticMarkup(
      createElement(OnboardingCard, {
        onOpenModelSettings: () => undefined,
        onCreateAssistant: () => undefined,
        onDismiss: () => undefined,
      }),
    )
    expect(html).toContain('三步开始使用 autobot')
    expect(html).toContain('配置模型')
    expect(html).toContain('添加工作环境并新建助手')
    expect(html).toContain('发第一条消息')
    expect(html).toContain('新建助手')
    expect(html).toContain('关闭首次使用引导')
    expect(html).toContain('添加本机')
    expect(LOCAL_INSTALL_SAFETY_NOTE).toContain('--no-restart')
    expect(LOCAL_INSTALL_SAFETY_NOTE).toContain('令牌')
  })

  it('renders the encryption state note on the model settings status card', () => {
    const encrypted = renderToStaticMarkup(
      createElement(EncryptionStatusNote, { encryption: { label: '密钥已加密存储（AES-256-GCM · 主密钥版本 v1）', tone: 'ok' } }),
    )
    expect(encrypted).toContain('密钥已加密存储')
    expect(encrypted).toContain('AES-256-GCM')
    expect(encrypted).toContain('主密钥版本 v1')
    expect(encrypted).toContain('llm-encryption-note is-ok')

    const plaintext = renderToStaticMarkup(
      createElement(EncryptionStatusNote, { encryption: { label: '未配置主密钥，密钥以明文兼容模式存储', tone: 'warn' } }),
    )
    expect(plaintext).toContain('未配置主密钥，密钥以明文兼容模式存储')
    expect(plaintext).toContain('llm-encryption-note is-warn')

    const hidden = renderToStaticMarkup(
      createElement(EncryptionStatusNote, { encryption: { label: '', tone: 'muted' } }),
    )
    expect(hidden).toBe('')
  })

  it('renders provider presets in the add-provider form', () => {
    const html = renderToStaticMarkup(createElement(ProviderPresets, { onPick: () => undefined }))
    expect(html).toContain('常见服务商预设')
    expect(html).toContain('OpenAI 兼容')
    expect(html).toContain('DeepSeek')
    expect(html).toContain('Anthropic')
    expect(html).toContain('Ollama')
    expect(html).toContain('vLLM')
    expect(html).toContain('自定义')
    expect(html).not.toContain('sk-')
  })

  it('renders the local login security notice as a dismissible warning banner', () => {
    const on = renderToStaticMarkup(createElement(LocalLoginNotice, { enabled: true, onDismiss: () => undefined }))
    expect(on).toContain('本机免登模式已开启（WS_LOCAL_LOGIN=1），仅限本机体验，请勿暴露公网或用于生产')
    expect(on).toContain('local-login-notice')
    expect(on).toContain('role="status"')
    expect(on).toContain('关闭本机免登提示')
    expect(LOCAL_LOGIN_NOTICE_TEXT).toContain('WS_LOCAL_LOGIN=1')

    const off = renderToStaticMarkup(createElement(LocalLoginNotice, { enabled: false }))
    expect(off).toBe('')
  })
})
