/**
 * 助手会话内渲染 Reply type=form：一次一题，提交走 decide.form_answer（WakeSession）。
 */
import { useEffect, useMemo, useState } from 'react'
import { runPluginAction } from '../pluginFetch'
import { botTaskFormFailureText } from './botTaskFormFailureText'
import { botTaskFormMissingItemText } from './botTaskFormMissingItemText'

export type BotFormQuestion = {
  question?: string
  header?: string
  options?: { label?: string; description?: string }[]
  multiSelect?: boolean
  input?: string
  envKey?: string
  itemId?: string
}

type HostBotImFormProps = {
  sessionId: string
  callId: string
  title: string
  questions: BotFormQuestion[]
  onDone?: () => void
}

type RowState = {
  q: BotFormQuestion
  kind: 'choice' | 'text' | 'password'
  picked: Set<string>
  text: string
}

function kindOf(q: BotFormQuestion): RowState['kind'] {
  const input = String(q.input || '').trim()
  if (input === 'password' || input === 'text') return input
  return Array.isArray(q.options) && q.options.length ? 'choice' : 'text'
}

/** 表单收口后的气泡文案。回放与当场提交用同一句。 */
export function formHandledLead(title: string): string {
  const name = String(title || '').trim() || '提问'
  return `已处理「${name}」`
}

function answerOf(r: RowState): string {
  if (r.kind === 'choice') {
    const parts = Array.from(r.picked)
    if (r.text.trim()) parts.push(r.text.trim())
    return parts.join(', ')
  }
  return r.kind === 'password' ? r.text : r.text.trim()
}

export function HostBotImForm({ sessionId, callId, title, questions, onDone }: HostBotImFormProps) {
  const sid = String(sessionId || '').trim()
  const cid = String(callId || '').trim()
  const rows = useMemo(() => {
    const list = Array.isArray(questions) ? questions : []
    return list
      .filter((q) => q && String(q.question || '').trim())
      .map((q) => ({ q, kind: kindOf(q), picked: new Set<string>(), text: '' }) as RowState)
  }, [questions])
  const [step, setStep] = useState(0)
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)
  const [error, setError] = useState('')
  const [state, setState] = useState<RowState[]>(() => rows)

  const questionsKey = JSON.stringify(questions)
  useEffect(() => {
    setState(
      (Array.isArray(questions) ? questions : [])
        .filter((q) => q && String(q.question || '').trim())
        .map((q) => ({ q, kind: kindOf(q), picked: new Set<string>(), text: '' })),
    )
    setStep(0)
    setDone(false)
    setError('')
  }, [questionsKey, cid, questions])

  if (!sid || !state.length) {
    return <span className="host-bot-im-lead">{title || '提问'}</span>
  }
  if (done) {
    return <span className="host-bot-im-lead">{formHandledLead(title)}</span>
  }

  const row = state[step]
  if (!row) return null
  const multi = row.q.multiSelect === true
  const options = Array.isArray(row.q.options) ? row.q.options : []

  const patchRow = (next: Partial<RowState>) => {
    setState((prev) => prev.map((r, i) => (i === step ? { ...r, ...next } : r)))
  }

  const itemAnswers = () => {
    const answers: { id: string; decision: string }[] = []
    for (const r of state) {
      const id = String(r.q.itemId || '').trim()
      if (!id) continue
      const decision = answerOf(r)
      if (!decision) continue
      answers.push({ id, decision })
    }
    return answers
  }

  const finish = async (submit: boolean) => {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      if (submit) {
        const answers = itemAnswers()
        if (!answers.length) {
          setError(botTaskFormMissingItemText())
          return
        }
        await runPluginAction({
          sessionId: sid,
          plugin: 'decide',
          action: 'form_answer',
          input: { answers, ...(cid ? { callId: cid } : {}) },
        })
      } else {
        const ids = state
          .map((r) => String(r.q.itemId || '').trim())
          .filter(Boolean)
        for (let i = 0; i < ids.length; i++) {
          const last = i === ids.length - 1
          await runPluginAction({
            sessionId: sid,
            plugin: 'decide',
            action: 'drop',
            input: { id: ids[i], reason: '用户跳过', ...(last && cid ? { callId: cid } : {}) },
          })
        }
      }
      setDone(true)
      onDone?.()
    } catch (e) {
      setError(botTaskFormFailureText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="host-bot-im-form">
      <div className="host-bot-im-form-head">
        <span className="host-bot-im-form-title">{title || '提问'}</span>
        {state.length > 1 ? (
          <span className="host-bot-im-form-progress">
            {step + 1} / {state.length}
          </span>
        ) : null}
      </div>
      {row.q.header ? <span className="host-bot-im-form-chip">{String(row.q.header)}</span> : null}
      <p className="host-bot-im-form-prompt">{String(row.q.question || '').trim()}</p>
      {row.kind === 'choice' ? (
        <div className="host-bot-im-form-options">
          {options.map((opt, i) => {
            const label = String(opt?.label || '').trim()
            if (!label) return null
            const on = row.picked.has(label)
            return (
              <button
                key={label + i}
                type="button"
                className={'host-bot-im-form-opt' + (on ? ' is-on' : '')}
                onClick={() => {
                  const picked = new Set(row.picked)
                  if (multi) {
                    if (picked.has(label)) picked.delete(label)
                    else picked.add(label)
                    patchRow({ picked })
                  } else {
                    patchRow({ picked: new Set([label]), text: '' })
                  }
                }}
              >
                <span className="host-bot-im-form-key">{i + 1}</span>
                <span className="host-bot-im-form-opt-body">
                  <span className="host-bot-im-form-label">{label}</span>
                  {opt?.description ? (
                    <span className="host-bot-im-form-desc">{String(opt.description)}</span>
                  ) : null}
                </span>
              </button>
            )
          })}
          <input
            className="host-bot-im-form-field"
            placeholder="其他：输入你的回答"
            value={row.text}
            onChange={(e) => {
              const text = e.target.value
              if (!multi && text.trim()) patchRow({ text, picked: new Set() })
              else patchRow({ text })
            }}
          />
        </div>
      ) : (
        <>
          <input
            className="host-bot-im-form-field"
            type={row.kind === 'password' ? 'password' : 'text'}
            autoComplete={row.kind === 'password' ? 'new-password' : 'off'}
            placeholder={row.kind === 'password' ? '输入密码' : '输入你的回答'}
            value={row.text}
            onChange={(e) => patchRow({ text: e.target.value })}
            onKeyDown={(e) => {
              if (e.key !== 'Enter') return
              e.preventDefault()
              if (step < state.length - 1) setStep(step + 1)
              else void finish(true)
            }}
          />
          {row.kind === 'password' ? (
            <p className="host-bot-im-form-hint">密码只保存到工作区密钥文件，不会发给模型</p>
          ) : null}
        </>
      )}
      {error ? <p className="host-bot-im-form-error">{error}</p> : null}
      <div className="host-bot-im-form-actions">
        <button type="button" className="host-bot-im-form-btn" disabled={busy} onClick={() => void finish(false)}>
          跳过
        </button>
        <span className="host-bot-im-form-spacer" />
        {step > 0 ? (
          <button type="button" className="host-bot-im-form-btn" disabled={busy} onClick={() => setStep(step - 1)}>
            上一题
          </button>
        ) : null}
        {step < state.length - 1 ? (
          <button
            type="button"
            className="host-bot-im-form-btn is-primary"
            disabled={busy}
            onClick={() => setStep(step + 1)}
          >
            下一题
          </button>
        ) : (
          <button
            type="button"
            className="host-bot-im-form-btn is-primary"
            disabled={busy}
            onClick={() => void finish(true)}
          >
            提交
          </button>
        )}
      </div>
    </div>
  )
}
