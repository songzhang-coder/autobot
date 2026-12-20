import { useCallback, useEffect, useMemo, useState } from 'react'
import { patchEnv, readEnv, type BotScope, type SchemaProp } from './api'
import { useConfirm } from './ConfirmDialog'
import { Linkify } from './Linkify'
import { managedListFailureText } from './managedListFailureText'
import { Modal } from './Modal'
import { toast } from './plugin-sdk'

type Row = Record<string, unknown>
type Draft = Record<string, string>

type ManagedListEditorProps = {
  namespace: string
  /** 这次编辑所属的助手。 */
  scope: BotScope
  /** 所属插件标题，作为设置项标题前缀。 */
  category: string
  fieldKey: string
  title: string
  description: string
  prop: SchemaProp
}

type ItemField = { key: string; schema: SchemaProp }

/** 列表项可编辑字段：items.properties 中去掉 x-hidden，按 x-order 再按键名排。 */
function itemFields(prop: SchemaProp): ItemField[] {
  return Object.entries(prop.items?.properties || {})
    .filter(([, schema]) => !schema['x-hidden'])
    .map(([key, schema]) => ({ key, schema }))
    .sort((a, b) => (a.schema['x-order'] ?? 0) - (b.schema['x-order'] ?? 0) || a.key.localeCompare(b.key))
}

/** x-when：依赖同表单字段值；数组表示任一命中即可。 */
export function fieldVisible(schema: SchemaProp, draft: Draft): boolean {
  const when = schema['x-when']
  if (!when || typeof when !== 'object') return true
  for (const [dep, expect] of Object.entries(when)) {
    const got = String(draft[dep] ?? '').trim()
    const ok = Array.isArray(expect) ? expect.map(String).includes(got) : String(expect) === got
    if (!ok) return false
  }
  return true
}

function enumLabel(schema: SchemaProp, value: string): string {
  const label = schema['x-enumLabels']?.[value]
  return label && label.trim() ? label : value
}

/** 新增时的空草稿：取 schema default，枚举取第一项。 */
function emptyDraft(fields: ItemField[]): Draft {
  const draft: Draft = {}
  for (const { key, schema } of fields) {
    if (schema.default != null) draft[key] = String(schema.default)
    else if (schema.enum?.length) draft[key] = schema.enum[0]
    else draft[key] = ''
  }
  return draft
}

/** 已有行转编辑草稿：数组字段转逗号分隔 id，其余字段原样转字符串。 */
function rowToDraft(row: Row, fields: ItemField[]): Draft {
  const draft = emptyDraft(fields)
  for (const { key, schema } of fields) {
    const v = row[key]
    if (schema.type === 'array') {
      draft[key] = Array.isArray(v)
        ? v
            .map((item) =>
              item && typeof item === 'object' ? String((item as { id?: unknown }).id ?? '') : String(item ?? ''),
            )
            .map((s) => s.trim())
            .filter(Boolean)
            .join(', ')
        : ''
    } else if (v != null) {
      draft[key] = String(v)
    }
  }
  return draft
}

/**
 * 编辑草稿转回列表项：
 * 数组字段按逗号/空白拆成 [{id}]；数字字段转 number；其余字段按输入写入；
 * 保留原行的其它字段（含 x-hidden 字段），缺 id 时生成。
 */
function draftToRow(draft: Draft, fields: ItemField[], existing: Row | undefined): Row {
  const out: Row = { ...(existing || {}) }
  for (const { key, schema } of fields) {
    const raw = draft[key] ?? ''
    if (schema.type === 'array') {
      out[key] = raw
        .split(/[,，\s]+/)
        .map((s) => s.trim())
        .filter(Boolean)
        .map((id) => ({ id }))
    } else if (schema.type === 'number' || schema.type === 'integer') {
      const n = Number(raw)
      out[key] = Number.isFinite(n) ? n : 0
    } else {
      out[key] = raw
    }
  }
  if (out.id == null || String(out.id).trim() === '') {
    out.id = typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : `id-${Date.now()}`
  }
  return out
}

/** 行标题模板：x-itemLabel / x-itemId / id。 */
function labelTemplate(prop: SchemaProp): string {
  return prop['x-itemLabel'] || prop['x-itemId'] || 'id'
}

/** 行标题：模板含 `{field}` 时按字段拼，空括号去掉；否则取单字段。 */
function labelOf(row: Row, prop: SchemaProp): string {
  const key = labelTemplate(prop)
  if (key.includes('{')) {
    const out = key
      .replace(/\{(\w+)\}/g, (_, field: string) => String(row[field] ?? '').trim())
      .replace(/\s*\(\s*\)/g, '')
      .replace(/\s+/g, ' ')
      .trim()
    return out || String(row.id ?? '')
  }
  const v = row[key]
  return v != null && String(v).trim() ? String(v) : String(row.id ?? '')
}

/**
 * 列表展示标题：模板首个 `{field}`（如 defaultModel）同名时按出现顺序自动 +1、+2…
 * 与 LLM Switch listProviders 口径一致；只影响展示，不改存储。
 */
export function displayLabels(items: Row[], prop: SchemaProp): string[] {
  const template = labelTemplate(prop)
  const match = template.includes('{') ? template.match(/\{(\w+)\}/) : null
  const uniqueField = match?.[1] || ''
  if (!uniqueField) return items.map((row) => labelOf(row, prop))

  const seen = new Map<string, number>()
  return items.map((row) => {
    const raw = String(row[uniqueField] ?? '').trim()
    let display = raw
    if (raw) {
      const n = seen.get(raw) ?? 0
      seen.set(raw, n + 1)
      if (n > 0) display = `${raw}+${n}`
    }
    return labelOf({ ...row, [uniqueField]: display }, prop)
  })
}

/**
 * managed-list 集合编辑器：
 * 列表是用户级环境变量 fieldKey 的 JSON 数组；每次增改删后整体写入该键并重新读取。
 */
export function ManagedListEditor({ namespace, scope, category, fieldKey, title, description, prop }: ManagedListEditorProps) {
  const confirm = useConfirm()
  const fields = useMemo(() => itemFields(prop), [prop])
  const requiredKeys = prop.items?.required || []
  const [items, setItems] = useState<Row[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState<{ index: number | null; draft: Draft } | null>(null)
    const closeEditor = useCallback(() => {
    setEditing(null)
    setError('')
  }, [])
  const labels = useMemo(() => displayLabels(items, prop), [items, prop])

  /** 从用户级环境读取集合数组。 */
  const load = useCallback(async () => {
    setError('')
    try {
      const env = await readEnv(namespace, scope)
            setItems(Array.isArray(env[fieldKey]) ? (env[fieldKey] as Row[]) : [])
    } catch (err) {
      setError(managedListFailureText('load', err))
    } finally {
      setLoading(false)
    }
  }, [namespace, fieldKey, scope])

  useEffect(() => {
    void load()
  }, [load])

  /** 用新数组整体写入集合键，然后重新加载。 */
  async function persist(next: Row[]): Promise<void> {
    await patchEnv(namespace, { [fieldKey]: next }, scope)
    await load()
  }

  /** 提交新增/编辑弹窗。 */
  async function submit(): Promise<void> {
    if (!editing) return
    setBusy(true)
    setError('')
    try {
      const existing = editing.index != null ? items[editing.index] : undefined
            const row = draftToRow(editing.draft, fields, existing)
      for (const key of requiredKeys) {
        const f = fields.find((item) => item.key === key)
        if (f && !fieldVisible(f.schema, editing.draft)) continue
        const v = row[key]
        if (v == null || (typeof v === 'string' && !v.trim())) {
          // 必填校验是用户输入问题，不套用网络/权限类失败指引。
          setError(`${f?.schema.title || key} 为必填项`)
          return
        }
      }
      const next = [...items]
      if (editing.index == null) next.push(row)
      else next[editing.index] = row
      await persist(next)
      setEditing(null)
      toast('已保存', 'success')
    } catch (err) {
      setError(managedListFailureText('save', err))
    } finally {
      setBusy(false)
    }
  }

  /** 删除一项（先确认）。 */
  async function remove(index: number): Promise<void> {
    const ok = await confirm({
      title: '删除',
      message: `确认删除「${labels[index] || labelOf(items[index], prop)}」？`,
      confirmLabel: '删除',
      danger: true,
    })
    if (!ok) return
    setBusy(true)
    setError('')
    try {
            await persist(items.filter((_, i) => i !== index))
    } catch (err) {
      setError(managedListFailureText('delete', err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className={'pc-setting' + (items.length ? ' is-modified' : '')}>
      <div className="pc-setting-title">
        <span className="pc-setting-category">{category}: </span>
        {title}
      </div>
      {description ? (
        <div className="pc-setting-desc">
          <Linkify text={description} />
        </div>
      ) : null}
      <div className="pc-setting-control">
        {loading ? <p className="pc-setting-hint">加载中…</p> : null}
        {!loading ? (
          <ul className="pc-list">
            {items.map((row, index) => (
              <li key={String(row.id ?? index)} className="pc-list-row">
                <span className="pc-list-label">{labels[index]}</span>
                <span className="pc-list-actions">
                  <button
                    type="button"
                    className="pc-btn is-sm is-ghost"
                    disabled={busy}
                    onClick={() => setEditing({ index, draft: rowToDraft(row, fields) })}
                  >
                    编辑
                  </button>
                  <button
                    type="button"
                    className="pc-btn is-sm is-ghost is-danger-ghost"
                    disabled={busy}
                    onClick={() => void remove(index)}
                  >
                    删除
                  </button>
                </span>
              </li>
            ))}
            {!items.length ? <li className="pc-list-empty">暂无条目</li> : null}
          </ul>
        ) : null}
        <button
          type="button"
          className="pc-btn is-sm pc-list-add"
          disabled={busy || loading}
          onClick={() => setEditing({ index: null, draft: emptyDraft(fields) })}
        >
          添加项
        </button>
      </div>
            {error && !editing ? (
        <div className="pc-setting-error-row">
          <p className="pc-setting-error" role="alert">
            {error}
          </p>
          <button type="button" className="pc-btn is-sm" disabled={busy || loading} onClick={() => void load()}>
            重试加载
          </button>
        </div>
      ) : null}
      {editing ? (
        <Modal
          title={editing.index == null ? `添加${title}` : `编辑${title}`}
          onClose={closeEditor}
          locked={busy}
          footer={
            <>
              <button type="button" className="pc-btn is-ghost" disabled={busy} onClick={closeEditor}>
                取消
              </button>
              <button type="button" className="pc-btn is-primary" disabled={busy} onClick={() => void submit()}>
                {busy ? '保存中…' : '保存'}
              </button>
            </>
          }
        >
          {fields.map(({ key, schema }) => {
            if (!fieldVisible(schema, editing.draft)) return null
            const value = editing.draft[key] ?? ''
            const set = (next: string) =>
              setEditing((prev) => (prev ? { ...prev, draft: { ...prev.draft, [key]: next } } : prev))
            return (
              <label key={key} className="pc-field">
                <span className="pc-field-label">
                  {schema.title || key}
                  {requiredKeys.includes(key) ? <em className="pc-required">*</em> : null}
                </span>
                {schema.description ? <span className="pc-field-desc">{schema.description}</span> : null}
                {schema.enum?.length ? (
                  <select className="pc-input" value={value} onChange={(e) => set(e.target.value)}>
                    {schema.enum.map((opt) => (
                      <option key={opt} value={opt}>
                        {enumLabel(schema, opt)}
                      </option>
                    ))}
                  </select>
                ) : schema['x-widget'] === 'textarea' ? (
                  <textarea className="pc-input" rows={6} value={value} onChange={(e) => set(e.target.value)} />
                ) : (
                  <input
                    className="pc-input"
                    type={schema['x-secret'] ? 'password' : 'text'}
                    autoComplete={schema['x-secret'] ? 'new-password' : 'off'}
                    spellCheck={false}
                    value={value}
                    onFocus={schema['x-secret'] ? (e) => e.currentTarget.select() : undefined}
                    onChange={(e) => set(e.target.value)}
                  />
                )}
              </label>
            )
          })}
          {error ? (
            <p className="pc-error" role="alert">
              {error}
            </p>
          ) : null}
        </Modal>
      ) : null}
    </div>
  )
}
