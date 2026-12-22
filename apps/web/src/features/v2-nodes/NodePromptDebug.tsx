import { useState } from 'react'
import { Button } from '@/shared/ui'
import { runNodePrompt, type AssignedBot, type PromptResult } from './api'
import { userFacingNodeError } from './nodeModel'

/**
 * 内部调试：直接向节点下发一条 prompt（排障用，不是普通用户入口）。
 * 面板明确标注「内部调试」，避免被当成正式对话入口。
 */
export function NodePromptDebug({ nodeRef, bots }: { nodeRef: string; bots: AssignedBot[] }) {
  const [botId, setBotId] = useState(bots[0]?.botId || '')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<PromptResult | null>(null)
  const effectiveBotId = botId || bots[0]?.botId || ''

  const submit = async () => {
    if (!effectiveBotId) {
      setError('先给该节点分配一个 bot，或手工填写 botId。')
      return
    }
    if (!text.trim()) {
      setError('请输入要下发的提示内容。')
      return
    }
    setBusy(true)
    setError('')
    setResult(null)
    try {
      const res = await runNodePrompt(nodeRef, { botId: effectiveBotId, text })
      setResult(res)
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="v2n-block v2n-debug" aria-label="内部调试">
      <header className="v2n-block-head">
        <h4>内部调试</h4>
        <span className="v2n-debug-tag">仅供排障</span>
      </header>
      <p className="v2n-hint">直接向节点下发一条 prompt，不会进入普通聊天记录；仅用于自测与排障。</p>
      <label className="v2n-field">
        <span>目标 bot</span>
               <input
          value={botId}
          onChange={(event) => setBotId(event.target.value)}
          placeholder={bots[0]?.botId || 'botId'}
          aria-label="调试目标 bot"
        />
      </label>
      <label className="v2n-field">
        <span>提示内容</span>
        <textarea
          value={text}
          rows={3}
          onChange={(event) => setText(event.target.value)}
          aria-label="调试提示内容"
        />
      </label>
      {error ? (
        <p className="v2n-error" role="alert">
          {error}
        </p>
      ) : null}
      {result ? (
        <p className="v2n-hint">
          已下发：turnId={result.turnId || '—'} / sessionId={result.sessionId || '—'}
          {result.queued ? '（已排队）' : ''}
        </p>
      ) : null}
      <Button size="sm" onClick={() => void submit()} loading={busy}>
        下发调试 prompt
      </Button>
    </section>
  )
}
