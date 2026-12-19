import { useCallback, useEffect, useMemo, useState } from 'react'
import { ConfirmProvider, useConfirm } from '@/features/plugin-center/ConfirmDialog'
import {
  createLLMProvider,
  deleteLLMProvider,
  getLLMStatus,
  listLLMProviders,
  setDefaultLLMProvider,
  testLLMProvider,
  updateLLMProvider,
  type LLMProvider,
  type LLMStatus,
  type ProbeResult,
} from './api'
import {
  LLM_PROTOCOLS,
  applyProviderPreset,
  defaultProviderHint,
  emptyProviderForm,
  encryptionStatusView,
  providerDeleteView,
  modelSettingsErrorMessage,
  providerKeyLabel,
  providerMeta,
  statusView,
  validateProviderForm,
  type ProviderForm,
} from './modelSettings'
import { EncryptionStatusNote } from './EncryptionStatusNote'
import { probeResultHint } from './probeResultHint'
import { ProviderPresets } from './ProviderPresets'
import { ModelSettingsOnboarding } from './modelSettingsOnboarding'
import './model-settings.css'

/** 平台默认模型设置：状态卡 + 服务商 CRUD/默认/连通性测试。 */
export function ModelSettingsPanel() {
  return (
    <ConfirmProvider>
      <ModelSettingsBody />
    </ConfirmProvider>
  )
}

function ModelSettingsBody() {
  const confirm = useConfirm()
  const [providers, setProviders] = useState<LLMProvider[]>([])
  const [status, setStatus] = useState<LLMStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [form, setForm] = useState<ProviderForm | null>(null)
  const [editingId, setEditingId] = useState('')
  const [saving, setSaving] = useState(false)
  const [busy, setBusy] = useState('')
  const [testResults, setTestResults] = useState<Record<string, ProbeResult>>({})

  const reload = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const [list, nextStatus] = await Promise.all([listLLMProviders(), getLLMStatus()])
      setProviders(list)
      setStatus(nextStatus)
    } catch (err) {
      setError(modelSettingsErrorMessage(err))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void reload()
  }, [reload])

    const summary = useMemo(() => statusView(status), [status])
  const encryption = useMemo(() => encryptionStatusView(status), [status])

  const openCreate = () => {
    setEditingId('')
    setForm(emptyProviderForm())
    setNotice('')
  }

  const openEdit = (p: LLMProvider) => {
    setEditingId(p.id)
    setForm({
      name: p.name,
      protocol: p.protocol,
      baseUrl: p.baseUrl,
      model: p.model,
      apiKey: '',
      authToken: '',
      clearApiKey: false,
      clearAuthToken: false,
    })
    setNotice('')
  }

  const updateForm = (patch: Partial<ProviderForm>) => {
    setForm((prev) => (prev ? { ...prev, ...patch } : prev))
  }

  const save = async () => {
    if (!form || saving) return
    const validation = validateProviderForm(form)
    if (validation) {
      setError(validation)
      return
    }
    setSaving(true)
    setError('')
    try {
      const base = {
        name: form.name.trim(),
        protocol: form.protocol,
        baseUrl: form.baseUrl.trim(),
        model: form.model.trim(),
      }
      if (editingId) {
        await updateLLMProvider(editingId, {
          ...base,
          ...(form.apiKey.trim() ? { apiKey: form.apiKey.trim() } : {}),
          ...(form.authToken.trim() ? { authToken: form.authToken.trim() } : {}),
          clearApiKey: form.clearApiKey,
          clearAuthToken: form.clearAuthToken,
        })
        setNotice('已保存，修改后立即生效，无需重启网关')
      } else {
        await createLLMProvider({
          ...base,
          ...(form.apiKey.trim() ? { apiKey: form.apiKey.trim() } : {}),
          ...(form.authToken.trim() ? { authToken: form.authToken.trim() } : {}),
        })
        setNotice('已添加。可在列表中设为默认，修改后立即生效')
      }
      setForm(null)
      setEditingId('')
      await reload()
    } catch (err) {
      setError(modelSettingsErrorMessage(err))
    } finally {
      setSaving(false)
    }
  }

  const makeDefault = async (p: LLMProvider) => {
    const ok = await confirm({
      title: '设为默认模型',
      message: `之后未单独选择模型的会话将使用「${p.name}」（${p.model}）。确认切换？`,
      confirmLabel: '设为默认',
    })
    if (!ok) return
    setBusy(p.id)
    setError('')
    try {
      await setDefaultLLMProvider(p.id)
      setNotice('已切换默认模型，立即生效')
      await reload()
    } catch (err) {
      setError(modelSettingsErrorMessage(err))
    } finally {
      setBusy('')
    }
  }

    const remove = async (p: LLMProvider) => {
    const view = providerDeleteView(p, providers.length)
    // 还有其它服务商时的默认项：不发删除请求，直接给「先设为默认」的可操作提示。
    if (view.blocked) {
      setNotice('')
      setError(view.message)
      return
    }
    const ok = await confirm({
      title: view.title,
      message: view.message,
      confirmLabel: '删除',
      danger: true,
    })
    if (!ok) return
    setBusy(p.id)
    setError('')
    try {
      await deleteLLMProvider(p.id)
      setNotice(p.isDefault ? `已删除「${p.name}」，当前没有默认模型` : `已删除「${p.name}」`)
      await reload()
    } catch (err) {
      setError(modelSettingsErrorMessage(err))
    } finally {
      setBusy('')
    }
  }

  const test = async (p: LLMProvider) => {
    setBusy(p.id)
    setError('')
    try {
      const result = await testLLMProvider(p.id)
      setTestResults((prev) => ({ ...prev, [p.id]: result }))
    } catch (err) {
      setError(modelSettingsErrorMessage(err))
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="llm-settings">
      <section className={`llm-status-card is-${summary.tone}`} aria-live="polite">
        <div className="llm-status-copy">
          <h2 className="llm-status-title">{summary.title}</h2>
          {summary.detail ? <p className="llm-status-detail">{summary.detail}</p> : null}
                    {status ? <p className="llm-status-count">已保存 {status.count} 个服务商</p> : null}
          <EncryptionStatusNote encryption={encryption} />
        </div>
        <button type="button" className="pc-btn is-primary" onClick={openCreate} disabled={loading || saving}>
          添加服务商
        </button>
      </section>

      <p className="llm-hint">修改后立即生效，无需重启网关。密钥只保存在服务端，不会在页面或接口响应中显示。</p>
      {error ? (
        <div className="llm-error-row">
          <p className="pc-error" role="alert">
            {error}
          </p>
          {!form && !loading ? (
            <button type="button" className="pc-btn is-sm" onClick={() => void reload()} disabled={saving}>
              重试加载
            </button>
          ) : null}
        </div>
      ) : null}
      {notice ? (
        <p className="llm-notice" role="status">
          {notice}
        </p>
      ) : null}

      {form ? (
        <form
          className="llm-form"
          onSubmit={(event) => {
            event.preventDefault()
            void save()
          }}
        >
          <div className="llm-form-head">
            <h3>{editingId ? '编辑服务商' : '添加服务商'}</h3>
            <button type="button" className="pc-btn is-ghost" onClick={() => setForm(null)}>
              取消
            </button>
          </div>
          {!editingId ? (
            <ProviderPresets
              onPick={(preset) =>
                setForm((prev) => (prev ? applyProviderPreset(prev, preset) : prev))
              }
            />
          ) : null}
          <div className="llm-form-grid">
            <label className="llm-field">
              <span>名称</span>
              <input
                className="pc-input"
                value={form.name}
                onChange={(e) => updateForm({ name: e.target.value })}
                placeholder="例如 OpenAI"
                autoFocus
              />
            </label>
            <label className="llm-field">
              <span>协议</span>
              <select
                className="pc-input"
                value={form.protocol}
                onChange={(e) => updateForm({ protocol: e.target.value })}
              >
                {LLM_PROTOCOLS.map((p) => (
                  <option key={p} value={p}>
                    {p}
                  </option>
                ))}
              </select>
            </label>
            <label className="llm-field llm-field-wide">
              <span>Base URL</span>
              <input
                className="pc-input"
                value={form.baseUrl}
                onChange={(e) => updateForm({ baseUrl: e.target.value })}
                placeholder="https://api.openai.com/v1（cursor 可留空）"
              />
            </label>
            <label className="llm-field">
              <span>模型名</span>
              <input
                className="pc-input"
                value={form.model}
                onChange={(e) => updateForm({ model: e.target.value })}
                placeholder="例如 gpt-4o-mini"
              />
            </label>
            <label className="llm-field">
              <span>API Key</span>
              <input
                className="pc-input"
                type="password"
                autoComplete="new-password"
                value={form.apiKey}
                onChange={(e) => updateForm({ apiKey: e.target.value })}
                placeholder={editingId ? '留空保持不变' : '可选'}
              />
            </label>
            <label className="llm-field">
              <span>Auth Token（可选）</span>
              <input
                className="pc-input"
                type="password"
                autoComplete="new-password"
                value={form.authToken}
                onChange={(e) => updateForm({ authToken: e.target.value })}
                placeholder={editingId ? '留空保持不变' : '可选'}
              />
            </label>
          </div>
          {editingId ? (
            <div className="llm-clear-options">
              <label>
                <input
                  type="checkbox"
                  checked={form.clearApiKey}
                  onChange={(e) => updateForm({ clearApiKey: e.target.checked })}
                />
                清除已保存的 API Key
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={form.clearAuthToken}
                  onChange={(e) => updateForm({ clearAuthToken: e.target.checked })}
                />
                清除已保存的 Auth Token
              </label>
            </div>
          ) : null}
          <div className="llm-form-actions">
            <button type="submit" className="pc-btn is-primary" disabled={saving} aria-busy={saving}>
              {saving ? '保存中…' : '保存'}
            </button>
          </div>
        </form>
      ) : null}

            <section className="llm-provider-list" aria-label="模型服务商列表">
        {!loading && providers.length > 0 && !providers.some((p) => p.isDefault) ? (
          <p className="llm-hint is-warn">
            当前没有默认模型：请把某个服务商「设为默认」，或添加服务商；否则新会话会提示未配置模型。
          </p>
        ) : null}
        {loading ? (
          <p className="pc-empty">加载中…</p>
        ) : providers.length === 0 ? (
          <>
            <ModelSettingsOnboarding />
            <p className="pc-empty">还没有保存的服务商。点击上方「添加服务商」开始。</p>
          </>
        ) : (
          providers.map((p) => {
            const result = testResults[p.id]
            return (
              <article className="llm-provider-row" key={p.id}>
                <div className="llm-provider-main">
                  <div className="llm-provider-title">
                    <strong>{p.name}</strong>
                                        {p.isDefault ? <span className="llm-badge is-default">当前默认</span> : null}
                    <span className="llm-badge">{p.protocol}</span>
                  </div>
                  <p className="llm-provider-meta">{providerMeta(p)}</p>
                  <p className="llm-provider-keys">{providerKeyLabel(p)}</p>
                  {defaultProviderHint(p, providers.length) ? (
                    <p className="llm-provider-hint">{defaultProviderHint(p, providers.length)}</p>
                  ) : null}
                  {result ? (
                    <>
                      <p className={`llm-test-result ${result.ok ? 'is-ok' : 'is-fail'}`}>
                        测试：{result.ok ? '成功' : '失败'}
                        {result.status ? ` · HTTP ${result.status}` : ''} · {result.latencyMs}ms
                        {result.message ? ` · ${result.message}` : ''}
                      </p>
                      {!result.ok && probeResultHint(result) ? (
                        <p className="llm-provider-hint">{probeResultHint(result)}</p>
                      ) : null}
                    </>
                  ) : null}
                </div>
                <div className="llm-provider-actions">
                  {!p.isDefault ? (
                    <button type="button" className="pc-btn is-sm" disabled={busy === p.id} onClick={() => void makeDefault(p)}>
                      设为默认
                    </button>
                  ) : null}
                  <button type="button" className="pc-btn is-sm" disabled={busy === p.id} onClick={() => void test(p)} aria-busy={busy === p.id}>
                    {busy === p.id ? '测试中…' : '测试连通性'}
                  </button>
                  <button type="button" className="pc-btn is-sm" disabled={busy === p.id} onClick={() => openEdit(p)}>
                    编辑
                  </button>
                  <button type="button" className="pc-btn is-sm is-danger" disabled={busy === p.id} onClick={() => void remove(p)}>
                    删除
                  </button>
                </div>
              </article>
            )
          })
        )}
      </section>
    </div>
  )
}
