import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, Codicon, EmptyState, LoadingState, Modal } from '@/shared/ui'
import { listNodeBots, listNodes } from '@/features/v2-nodes/api'
import { fetchWakeHistory, pauseBotWake, rerunWakeRun, resumeBotWake } from './api'
import {
  TASK_RUN_STATUS_OPTIONS,
  formatTaskAbsoluteTime,
  formatTaskRelativeTime,
  taskCountsText,
  taskErrorSummary,
  taskTriggerSummary,
  wakeStatusLabel,
  wakeStatusTone,
  wakeTriggerLabel,
  type WakeHistoryView,
  type WakeQueueView,
  type WakeRunView,
} from './taskHistoryModel'
import { taskApiFailureText } from './taskFailureText'
import './taskHistory.css'

type TaskCandidate = {
  key: string
  nodeId: string
  nodeName: string
  online: boolean
  botId: string
  botTitle: string
}

type Props = {
  open: boolean
  onClose: () => void
  /** 失败通知/深链带上的 runId，用于打开后定位与高亮。 */
  highlightRunId?: string
}

type ActionState = '' | 'pause' | 'resume' | 'rerun'

function candidateKey(nodeId: string, botId: string): string {
  return `${nodeId}\u0000${botId}`
}

export function TaskHistoryDialog({ open, onClose, highlightRunId }: Props) {
  const [candidates, setCandidates] = useState<TaskCandidate[]>([])
  const [candidatesLoading, setCandidatesLoading] = useState(false)
  const [candidatesError, setCandidatesError] = useState('')
  const [selectedKey, setSelectedKey] = useState('')
  const [status, setStatus] = useState('')
  const [data, setData] = useState<WakeHistoryView | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [expanded, setExpanded] = useState('')
  const [confirmRun, setConfirmRun] = useState('')
  const [action, setAction] = useState<ActionState>('')
  const [actionRun, setActionRun] = useState('')
  const [now, setNow] = useState(() => Date.now() / 1000)
  const highlightRef = useRef('')

  const selected = useMemo(
    () => candidates.find((c) => c.key === selectedKey) || null,
    [candidates, selectedKey],
  )

  const loadCandidates = useCallback(async () => {
    setCandidatesLoading(true)
    setCandidatesError('')
    try {
      const nodes = await listNodes()
      const rows: TaskCandidate[] = []
      for (const node of nodes) {
        let bots: Awaited<ReturnType<typeof listNodeBots>> = []
        try {
          bots = await listNodeBots(node.id)
        } catch {
          bots = []
        }
        for (const bot of bots) {
          rows.push({
            key: candidateKey(node.id, bot.botId),
            nodeId: node.id,
            nodeName: node.name || node.nodeId || node.id,
            online: node.online === true,
            botId: bot.botId,
            botTitle: bot.title || bot.botId,
          })
        }
      }
      setCandidates(rows)
      if (!selectedKey && rows.length > 0) setSelectedKey(rows[0].key)
    } catch (err) {
      setCandidatesError(err instanceof Error ? err.message : taskApiFailureText('load', 0))
    } finally {
      setCandidatesLoading(false)
    }
  }, [selectedKey])

  const loadHistory = useCallback(
    async (candidate: TaskCandidate | null, showSpinner = true) => {
      if (!candidate) {
        setData(null)
        return
      }
      if (showSpinner) setLoading(true)
      setError('')
      try {
        const result = await fetchWakeHistory(candidate.nodeId, {
          botId: candidate.botId,
          status,
          limit: 50,
        })
        setData(result)
        setNow(Date.now() / 1000)
      } catch (err) {
        setError(err instanceof Error ? err.message : taskApiFailureText('load', 0))
      } finally {
        if (showSpinner) setLoading(false)
      }
    },
    [status],
  )

  useEffect(() => {
    if (!open) return
    highlightRef.current = String(highlightRunId || '').trim()
    if (highlightRef.current) setExpanded(highlightRef.current)
    void loadCandidates()
    // 只在打开时加载候选，避免每次渲染重复拉取。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  useEffect(() => {
    if (!open || !selected) return
    void loadHistory(selected)
  }, [open, selected, loadHistory])

  const refresh = useCallback(() => {
    setNotice('')
    void loadHistory(selected)
  }, [loadHistory, selected])

  const onPauseResume = useCallback(
    async (next: 'pause' | 'resume') => {
      if (!selected || action) return
      setAction(next)
      setActionRun('')
      setError('')
      setNotice('')
      try {
        if (next === 'pause') await pauseBotWake(selected.botId)
        else await resumeBotWake(selected.botId)
        setNotice(next === 'pause' ? '已下发暂停唤醒请求；稍后刷新可确认状态。' : '已下发恢复唤醒请求；稍后刷新可确认状态。')
        window.setTimeout(() => void loadHistory(selected, false), 400)
      } catch (err) {
        setError(err instanceof Error ? err.message : taskApiFailureText(next, 0))
      } finally {
        setAction('')
      }
    },
    [action, loadHistory, selected],
  )

  const onRerun = useCallback(
    async (run: WakeRunView) => {
      if (!selected || action) return
      setAction('rerun')
      setActionRun(run.wakeId)
      setError('')
      setNotice('')
      try {
        await rerunWakeRun(selected.botId, run.wakeId)
        setNotice('已下发重跑请求，可在下方「事件队列」看到排队记录。')
        setConfirmRun('')
        window.setTimeout(() => void loadHistory(selected, false), 400)
      } catch (err) {
        setError(err instanceof Error ? err.message : taskApiFailureText('rerun', 0))
      } finally {
        setAction('')
        setActionRun('')
      }
    },
    [action, loadHistory, selected],
  )

  const runs = data?.runs || []
  const queue = data?.queue || []
  const highlight = highlightRef.current

  return (
    <Modal
      open={open}
      title="任务历史"
      meta="查看助手唤醒记录、事件队列与失败原因；暂停/恢复与重跑经网关下发到 runtime，本地执行、不回传敏感字段。"
      size="xl"
      onClose={onClose}
      bodyClassName="task-history-body"
    >
      <div className="task-page">
        {candidatesLoading ? <LoadingState>正在加载助手与节点…</LoadingState> : null}
        {candidatesError ? (
          <div className="task-banner is-error" role="alert">
            {candidatesError}
            <Button size="sm" onClick={() => void loadCandidates()}>
              重试
            </Button>
          </div>
        ) : null}
        {!candidatesLoading && !candidatesError && candidates.length === 0 ? (
          <EmptyState>
            还没有已分配到节点的助手。请先在「节点」页把助手分配给在线节点，再回来看任务历史。
          </EmptyState>
        ) : null}

        {candidates.length > 0 ? (
          <>
            <div className="task-toolbar">
              <label className="task-field">
                <span>助手</span>
                <select
                  aria-label="选择助手"
                  value={selectedKey}
                  onChange={(event) => {
                    setSelectedKey(event.target.value)
                    setNotice('')
                    setError('')
                    setExpanded('')
                  }}
                >
                  {candidates.map((candidate) => (
                    <option key={candidate.key} value={candidate.key}>
                      {candidate.botTitle} · {candidate.nodeName}
                      {candidate.online ? '' : '（离线）'}
                    </option>
                  ))}
                </select>
              </label>
              <label className="task-field">
                <span>状态</span>
                <select
                  aria-label="按状态筛选"
                  value={status}
                  onChange={(event) => setStatus(event.target.value)}
                >
                  {TASK_RUN_STATUS_OPTIONS.map((option) => (
                    <option key={option.value} value={option.value}>
                      {option.label}
                    </option>
                  ))}
                </select>
              </label>
              <div className="task-actions">
                <Button
                  size="sm"
                  onClick={refresh}
                  loading={loading}
                  aria-label="刷新任务历史"
                >
                  刷新
                </Button>
                <Button
                  size="sm"
                  variant={data?.paused ? 'primary' : 'default'}
                  onClick={() => void onPauseResume(data?.paused ? 'resume' : 'pause')}
                  loading={action === 'pause' || action === 'resume'}
                  disabled={!!action}
                  aria-label={data?.paused ? '恢复唤醒' : '暂停唤醒'}
                >
                  {data?.paused ? '恢复唤醒' : '暂停唤醒'}
                </Button>
              </div>
            </div>

            {selected && !selected.online ? (
              <div className="task-banner is-warn" role="status">
                该节点当前离线，无法读取任务历史；启动设备上的 AutoAI runtime 后可重试。
              </div>
            ) : null}
            {notice ? (
              <div className="task-banner is-success" role="status">
                {notice}
              </div>
            ) : null}
            {error ? (
              <div className="task-banner is-error" role="alert">
                {error}
              </div>
            ) : null}

            <div className="task-summary" role="status">
              <span>{data ? taskCountsText(data) : '尚未加载'}</span>
              {data?.paused ? (
                <span className="task-pause-badge">
                  已暂停{data.pausedAt ? `（${formatTaskRelativeTime(data.pausedAt, now)}）` : ''}
                </span>
              ) : null}
              {data?.nextWakeAt ? (
                <span>下次唤醒：{formatTaskAbsoluteTime(data.nextWakeAt)}</span>
              ) : null}
            </div>

            {loading ? <LoadingState>正在读取任务历史…</LoadingState> : null}
            {!loading && data && runs.length === 0 ? (
              <EmptyState>
                还没有唤醒记录。定时/事件唤醒执行后（或失败重试后）会出现在这里；可先点「刷新」。
              </EmptyState>
            ) : null}

            {runs.length > 0 ? (
              <ul className="task-run-list" aria-label="唤醒记录">
                {runs.map((run) => {
                  const openDetail = expanded === run.wakeId || highlight === run.wakeId
                  const tone = wakeStatusTone(run.status)
                  return (
                    <li
                      key={run.wakeId}
                      className={'task-run-card' + (highlight === run.wakeId ? ' is-highlight' : '')}
                      data-run-id={run.wakeId}
                    >
                      <div className="task-run-head">
                        <span className={`task-badge is-${tone}`}>{wakeStatusLabel(run.status)}</span>
                        <span className="task-trigger">{wakeTriggerLabel(run.trigger)}</span>
                        <span className="task-time" title={formatTaskAbsoluteTime(run.startedAt)}>
                          {formatTaskRelativeTime(run.startedAt, now)}
                        </span>
                        {typeof run.attempt === 'number' && run.attempt > 1 ? (
                          <span className="task-attempt">第 {run.attempt} 次</span>
                        ) : null}
                        {run.eventId ? <span className="task-event">事件 {run.eventId}</span> : null}
                        <Button
                          size="sm"
                          onClick={() => setExpanded(openDetail ? '' : run.wakeId)}
                          aria-expanded={openDetail}
                          aria-label={openDetail ? '收起详情' : '展开详情'}
                        >
                          {openDetail ? '收起' : '详情'}
                        </Button>
                      </div>
                      <div className="task-run-error" title={run.lastError || ''}>
                        {run.status === 'failed' ? taskErrorSummary(run.lastError, 160) : '—'}
                      </div>
                      {openDetail ? (
                        <div className="task-run-detail">
                          <div>
                            <strong>唤醒 ID：</strong>
                            <code>{run.wakeId}</code>
                          </div>
                          <div>
                            <strong>触发文本：</strong>
                            {taskTriggerSummary(run.triggerText, 300)}
                          </div>
                          <div>
                            <strong>失败原因：</strong>
                            {taskErrorSummary(run.lastError, 2000)}
                          </div>
                          <div>
                            <strong>开始 / 结束：</strong>
                            {formatTaskAbsoluteTime(run.startedAt)} /{' '}
                            {formatTaskAbsoluteTime(run.finishedAt)}
                          </div>
                          {run.rerunOf ? (
                            <div>
                              <strong>重跑来源：</strong>
                              <code>{run.rerunOf}</code>
                            </div>
                          ) : null}
                          <div className="task-run-ops">
                            {confirmRun === run.wakeId ? (
                              <>
                                <span role="status">确认重跑这条记录？会按原触发文本入队。</span>
                                <Button
                                  size="sm"
                                  variant="primary"
                                  loading={action === 'rerun' && actionRun === run.wakeId}
                                  disabled={!!action}
                                  onClick={() => void onRerun(run)}
                                  aria-label="确认重跑"
                                >
                                  确认重跑
                                </Button>
                                <Button
                                  size="sm"
                                  onClick={() => setConfirmRun('')}
                                  disabled={!!action}
                                  aria-label="取消重跑"
                                >
                                  取消
                                </Button>
                              </>
                            ) : (
                              <Button
                                size="sm"
                                onClick={() => setConfirmRun(run.wakeId)}
                                disabled={data?.paused === true || !!action}
                                aria-label="重跑此记录"
                                title={data?.paused ? '助手已暂停，恢复唤醒后再重跑' : ''}
                              >
                                重跑
                              </Button>
                            )}
                          </div>
                        </div>
                      ) : null}
                    </li>
                  )
                })}
              </ul>
            ) : null}

            {queue.length > 0 ? (
              <section className="task-queue" aria-label="事件队列">
                <h4>
                  <Codicon name="history" /> 事件队列（{queue.length}）
                </h4>
                <ul>
                  {queue.map((row: WakeQueueView) => (
                    <li key={row.queueId}>
                      <span className={`task-badge is-${wakeStatusTone(row.status)}`}>
                        {wakeStatusLabel(row.status)}
                      </span>
                      <span className="task-trigger">{wakeTriggerLabel(row.trigger)}</span>
                      <span className="task-time">{formatTaskRelativeTime(row.createdAt, now)}</span>
                      <span className="task-queue-text">{taskTriggerSummary(row.text, 160)}</span>
                    </li>
                  ))}
                </ul>
              </section>
            ) : null}
          </>
        ) : null}
      </div>
    </Modal>
  )
}
