import { useEffect, useRef, useState } from 'react'
import { fetchBots, patchEnv, type BotOption, type BotScope } from './api'
import { useConfirm } from './ConfirmDialog'
import { Linkify } from './Linkify'
import { QrBox } from './QrBox'
import { settingItemFailureText } from './settingItemFailureText'
import { runAction as runPluginAction, toast } from './plugin-sdk'
import type { FieldAction } from './api'
import type { ScalarField } from './schemaFields'

/** 二维码字段轮询间隔（毫秒）。 */
const POLL_DELAY = 1500

/** 输入停顿多久后自动保存（毫秒）。 */
const SAVE_DELAY = 700

type SaveState = 'idle' | 'saving' | 'saved'

type SettingItemProps = {
  /** 插件设置命名空间，字段按钮也按它定位插件执行 action。 */
  namespace: string
  /** 这次编辑所属的助手。保存、按钮和轮询都带上它，不跟当前聊天的助手走。 */
  scope: BotScope
  /** 所属插件标题，作为设置项标题前缀。 */
  category: string
  field: ScalarField
  /** 已保存的值（缺省时为 schema default）。 */
  initialValue: string
  /** 保存成功后回报新值，搜索过滤导致重新挂载时用它作为初值。 */
  onSaved: (key: string, value: string) => void
  /** 字段按钮的 action 执行成功后调用，由分区重新读取设置。 */
  onActionDone: () => void
}

type PendingSave = { value: string; scope: BotScope }

/** 校验输入：必填项不能为空，数字字段必须是有限数字；通过返回空串。 */
function validate(field: ScalarField, raw: string): string {
  if (field.required && !raw.trim()) return `${field.title} 为必填项`
  if ((field.type === 'number' || field.type === 'integer') && raw.trim() && !Number.isFinite(Number(raw))) {
    return `${field.title} 必须是数字`
  }
  return ''
}

/** 输入值按字段类型转成要写入设置对象的值。 */
function coerce(field: ScalarField, raw: string): unknown {
  if (field.type === 'number' || field.type === 'integer') return raw.trim() ? Number(raw) : null
  return raw
}

/**
 * 单个设置项（VS Code 设置页交互）：
 * - 标题为「插件: 字段名」，下方说明与控件；值不同于默认值时左侧显示修改标记并可恢复默认；
 * - 输入停顿后自动保存，失焦立即保存，卸载时把未落盘的修改写掉；
 * - 只读字段（脚本生成，如 SSH 公钥）只展示并可复制；
 * - 声明了 x-action / x-actions 的字段带按钮，执行对应 action，动作信封里的 envPatch.user 由平台写入后重新读取。
 */
export function SettingItem({ namespace, scope, category, field, initialValue, onSaved, onActionDone }: SettingItemProps) {
  const confirm = useConfirm()
  const [running, setRunning] = useState(false)
  const [value, setValue] = useState(initialValue)
  const saved = useRef(initialValue)
  const [state, setState] = useState<SaveState>('idle')
  const [error, setError] = useState('')
  const [qrHint, setQrHint] = useState('')
  const timer = useRef<number | null>(null)
  const pending = useRef<PendingSave | null>(null)

  /** 把指定值写入这个助手的插件设置；与上次保存值相同或校验不通过时跳过。 */
  async function commit(next: string, owner: BotScope): Promise<void> {
    pending.current = null
    const problem = validate(field, next)
    setError(problem)
    if (problem || next === saved.current) return
    setState('saving')
    try {
      await patchEnv(namespace, { [field.key]: coerce(field, next) }, owner)
      saved.current = next
      onSaved(field.key, next)
      setState('saved')
    } catch (err) {
      setState('idle')
      setError(settingItemFailureText('save', err))
    }
  }

  /** 取消待保存计时并立即保存当前待写值。写入发起编辑时的那个助手。 */
  function flush(): void {
    if (timer.current != null) {
      window.clearTimeout(timer.current)
      timer.current = null
    }
    const job = pending.current
    if (job) void commit(job.value, job.scope)
  }

  /** 输入变更：更新显示值并在停顿后自动保存。 */
  function onInput(next: string): void {
    setValue(next)
    setState('idle')
    const job: PendingSave = { value: next, scope }
    pending.current = job
    if (timer.current != null) window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      timer.current = null
      if (pending.current === job) void commit(job.value, job.scope)
    }, SAVE_DELAY)
  }

  useEffect(() => {
    if (state !== 'saved') return
    const t = window.setTimeout(() => setState('idle'), 3000)
    return () => window.clearTimeout(t)
  }, [state])

  useEffect(() => {
    setValue(initialValue)
    saved.current = initialValue
    pending.current = null
    setQrHint('')
  }, [initialValue])

  useEffect(() => {
    if (field.widget !== 'qrcode' || !field.pollAction || !value.trim()) return
    let cancelled = false
    let handle = 0
    const tick = async () => {
      try {
        const st = await runPluginAction(field.pollAction || '', {}, namespace, scope)
        if (cancelled) return
        const hint = String(st.hint || '')
        const error = String(st.error || '')
        if (hint) setQrHint(hint)
        if (st.done) {
          const msg = String(st.toast || '')
          if (msg) toast(msg, 'success')
          onActionDone()
          return
        }
        if (error) {
          setError(settingItemFailureText('poll', error))
          return
        }
      } catch (err) {
        if (!cancelled) setError(settingItemFailureText('poll', err))
        return
      }
      handle = window.setTimeout(() => void tick(), POLL_DELAY)
    }
    handle = window.setTimeout(() => void tick(), POLL_DELAY)
    return () => {
      cancelled = true
      window.clearTimeout(handle)
    }
  }, [field.pollAction, field.widget, namespace, onActionDone, scope, value])

  const flushRef = useRef(flush)
  flushRef.current = flush
  useEffect(() => () => flushRef.current(), [])

  /** 复制只读字段到剪贴板。 */
  function copy(): void {
    navigator.clipboard
      .writeText(value)
      .then(() => toast('已复制', 'success'))
      .catch(() => setError('复制失败：请手动选中复制'))
  }

  /** 按字段声明的显示条件决定按钮是否出现。 */
  function actionVisible(action: FieldAction): boolean {
    if (action.whenNotPrefix && value.startsWith(action.whenNotPrefix)) return false
    if (action.whenPrefix && !value.startsWith(action.whenPrefix)) return false
    return true
  }

  /** 执行字段声明的 action。 */
  async function runFieldAction(action: FieldAction): Promise<void> {
    const label = action.label || '执行'
    if (action.confirm && !(await confirm({ title: label, message: action.confirm, confirmLabel: label, danger: true }))) return
    setRunning(true)
    setError('')
    try {
      await runPluginAction(action.id, undefined, namespace, scope)
      toast(`${label}成功`, 'success')
      onActionDone()
    } catch (err) {
      setError(settingItemFailureText('action', err))
    } finally {
      setRunning(false)
    }
  }

  const actionButton = field.actions.filter(actionVisible).map((action) => (
    <button
      key={action.id}
      type="button"
      className="pc-btn is-sm"
      disabled={running}
      onClick={() => void runFieldAction(action)}
    >
      {running ? '处理中…' : action.label || '执行'}
    </button>
  ))

  const isQr = field.widget === 'qrcode'
  const isStatus = field.widget === 'status'
  const statusOn = isStatus && Boolean(field.okPrefix) && value.startsWith(field.okPrefix || '')

  const modified = !field.readOnly && value !== field.defaultValue
  const resettable = modified && field.defaultValue !== ''
  const numeric = field.type === 'number' || field.type === 'integer'

  return (
    <div className={'pc-setting' + (modified ? ' is-modified' : '') + (error ? ' is-invalid' : '')}>
      <div className="pc-setting-title">
        <span className="pc-setting-category">{category}: </span>
        {field.title}
        {field.required ? <em className="pc-required">*</em> : null}
        {state === 'saving' ? <span className="pc-setting-state">保存中…</span> : null}
        {state === 'saved' ? <span className="pc-setting-state is-saved">✓ 已保存</span> : null}
        {resettable ? (
          <button
            type="button"
            className="pc-setting-reset"
            title={`恢复默认值：${field.defaultValue}`}
            onClick={() => {
              setValue(field.defaultValue)
              void commit(field.defaultValue, scope)
            }}
          >
            恢复默认
          </button>
        ) : null}
      </div>
      {field.description ? (
        <div className="pc-setting-desc">
          <Linkify text={field.description} />
        </div>
      ) : null}
      <div className="pc-setting-control">
        {isStatus ? (
          <div className="pc-status">
            <span className={'pc-status-badge' + (statusOn ? ' is-on' : ' is-off')}>
              <span className="pc-status-dot" />
              {value || field.defaultValue}
            </span>
            {actionButton}
          </div>
        ) : isQr ? (
          <div className="pc-setting-qr">
            <QrBox text={value} />
            {qrHint ? <p className="pc-setting-hint">{qrHint}</p> : null}
            {actionButton}
          </div>
        ) : field.readOnly ? (
          <div className="pc-setting-inline">
            <textarea
              className="pc-input is-mono"
              readOnly
              rows={field.textarea ? 3 : 1}
              value={value}
              onFocus={(e) => e.currentTarget.select()}
            />
            <div className="pc-setting-buttons">
              <button type="button" className="pc-btn is-sm" onClick={copy}>
                复制
              </button>
              {actionButton}
            </div>
          </div>
        ) : field.widget === 'bot' ? (
          <BotSelect
            value={value}
            onPick={(next) => {
              setValue(next)
              void commit(next, scope)
            }}
          />
        ) : field.textarea ? (
          <textarea
            className="pc-input is-mono"
            rows={4}
            value={value}
            onChange={(e) => onInput(e.target.value)}
            onBlur={flush}
          />
        ) : (
          <input
            className={'pc-input' + (numeric ? ' is-narrow' : '') + (field.secret ? ' is-mono' : '')}
            type={numeric ? 'number' : field.secret ? 'password' : 'text'}
            autoComplete={field.secret ? 'new-password' : 'off'}
            spellCheck={false}
            value={value}
            placeholder={field.defaultValue}
            onFocus={field.secret ? (e) => e.currentTarget.select() : undefined}
            onChange={(e) => onInput(e.target.value)}
            onBlur={flush}
          />
        )}
      </div>
      {error ? (
        <p className="pc-setting-error" role="alert">
          {error}
        </p>
      ) : null}
    </div>
  )
}

function BotSelect({ value, onPick }: { value: string; onPick: (next: string) => void }) {
  const [bots, setBots] = useState<BotOption[]>([])
  const [loadError, setLoadError] = useState('')

  useEffect(() => {
    let cancelled = false
    void fetchBots()
      .then((rows) => {
        if (!cancelled) setBots(rows.filter((row) => String(row.id || '').trim()))
      })
      .catch((err: unknown) => {
        if (!cancelled) setLoadError(settingItemFailureText('loadBots', err))
      })
    return () => {
      cancelled = true
    }
  }, [])

  const known = bots.some((row) => row.id === value)
  return (
    <div>
      <select className="pc-input" value={value} onChange={(e) => onPick(e.target.value)}>
        <option value="">最近更新的助手</option>
        {value && !known ? <option value={value}>{value}</option> : null}
        {bots.map((row) => (
          <option key={row.id} value={row.id}>
            {String(row.title || '').trim() || '助手'}
          </option>
        ))}
      </select>
      {loadError ? (
        <p className="pc-setting-error" role="alert">
          {loadError}
        </p>
      ) : null}
    </div>
  )
}
