import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { EmptyState, LoadingState, Modal } from '@/shared/ui'
import { handleChatFileLinkClick } from '@/features/chat/chatFileLinkClick'
import { ChatRecallContext } from '@/features/chat/ChatTimelineMessage'
import { chatSessions } from '@/features/chat/session/chatSessions'
import { useChatSession } from '@/features/chat/session/hooks'
import { formatWakeAt, type BotTask } from '../botListApi'
import { pinHostChatSession, unpinHostChatSession } from '../hostChatBind'
import { postNative } from '../native'
import { botTimelineDetailErrorText } from './botTimelineDetailErrorText'
import { botRailLoadErrorText } from './botRailLoadErrorText'
import { HostBotChildDetail } from './HostBotChildDetail'
import { HostBotEntryDetail } from './HostBotEntryDetail'
import { loadBotRoundUnits } from './loadBotRoundUnits'
import {
  detailBeforeCursor,
  mergeBotRailByTime,
  mergeLiveBotTip,
  railDisplayText,
  shortSessionId,
  taskRailLead,
  type BotTimelineEntry,
} from './projectBotEntries'
import { useBotRail } from './useBotRail'
import {
  ImBubble,
  footBits,
  isNearBottom,
  roundKindLabel,
  taskStatus,
  tipFromView,
} from './hostBotTimelineModel'

export function HostBotTimeline({
  sessionId,
  tasks,
  onStopTask,
  stoppingTaskId,
  migrating = false,
}: {
  sessionId: string
  tasks?: readonly BotTask[]
  onStopTask?: (sessionId: string) => void
  stoppingTaskId?: string
  migrating?: boolean
}) {
  const view = useChatSession(sessionId)
  const live = view.turn !== 'idle'
  const { entries: railEntries, loading, error, olderError, hasMore, loadOlder, syncSilent } =
    useBotRail(sessionId)
  const [heldTip, setHeldTip] = useState<BotTimelineEntry[]>([])
  const sawLive = useRef(false)

  useEffect(() => {
    sawLive.current = false
    setHeldTip([])
  }, [sessionId])

  // 本轮 tip 单独挂着；历史轨不动。idle 后清 tip，向服务端拉定稿正文。
  useEffect(() => {
    if (live || view.timeline.pendingEcho) {
      setHeldTip(tipFromView(view.timeline, true))
      return
    }
    setHeldTip([])
  }, [live, view.timeline])

  useEffect(() => {
    if (live) {
      sawLive.current = true
      return
    }
    if (!sawLive.current) return
    sawLive.current = false
    void syncSilent()
  }, [live, syncSilent])

  const entries = useMemo(
    () => mergeLiveBotTip(railEntries, heldTip, live),
    [railEntries, heldTip, live],
  )

  const railRef = useRef<HTMLDivElement>(null)
  const landedSession = useRef('')
  const stickBottom = useRef(true)
  const scrollAnchor = useRef<{ prevHeight: number; prevTop: number; pinBottom: boolean } | null>(
    null,
  )
  const [openId, setOpenId] = useState<string | null>(null)
  const [openTaskId, setOpenTaskId] = useState<string | null>(null)
  const [modalSession, setModalSession] = useState(sessionId)
  const [detailEntry, setDetailEntry] = useState<BotTimelineEntry | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState('')
  if (modalSession !== sessionId) {
    setModalSession(sessionId)
    setOpenId(null)
    setOpenTaskId(null)
    setDetailEntry(null)
    setDetailError('')
  }
  const rail = useMemo(() => mergeBotRailByTime(entries, tasks || []), [entries, tasks])
  const opened = entries.find((entry) => entry.id === openId) || null
  const openedTask = (tasks || []).find((task) => task.sessionId === openTaskId) || null
  const taskView = useChatSession(openTaskId || '')
  const taskLive = !!openTaskId && taskView.turn !== 'idle'
  const liveLabel = (view.stage?.toolName || '').trim() || (live ? '进行中' : '')
  const detailBefore = useMemo(
    () => (openId ? detailBeforeCursor(entries, openId) : ''),
    [entries, openId],
  )
  const openedFrom = String(opened?.from || '').trim()
  const openedBefore = detailBefore || String(opened?.before || '').trim()
  const detailLoadKey = openId ? `${openId}|${openedFrom}|${openedBefore}` : ''
  const detailLoadedKeyRef = useRef('')
  const detailOpenIdRef = useRef<string | null>(null)

  const recall = useCallback(() => {
    void chatSessions.recall(sessionId)
  }, [sessionId])

  const requestOlder = useCallback(
    (pinBottom: boolean) => {
      const el = railRef.current
      if (el) {
        scrollAnchor.current = {
          prevHeight: el.scrollHeight,
          prevTop: el.scrollTop,
          pinBottom,
        }
      }
      return loadOlder()
    },
    [loadOlder],
  )

  useLayoutEffect(() => {
    const el = railRef.current
    if (!el) return
    const ready = !loading && rail.length > 0
    const justOpened = landedSession.current !== sessionId
    const anchor = scrollAnchor.current
    if (anchor) {
      scrollAnchor.current = null
      if (anchor.pinBottom) {
        el.scrollTop = el.scrollHeight
        stickBottom.current = true
      } else {
        el.scrollTop = anchor.prevTop + Math.max(0, el.scrollHeight - anchor.prevHeight)
        stickBottom.current = isNearBottom(el)
      }
    } else if (justOpened || stickBottom.current) {
      el.scrollTop = el.scrollHeight
      stickBottom.current = true
    }
    if (justOpened && ready) landedSession.current = sessionId
    if (!ready || !hasMore) return
    if (el.scrollHeight > el.clientHeight + 8) return
    void requestOlder(true)
  }, [sessionId, loading, rail.length, hasMore, requestOlder])

  useEffect(() => {
    const el = railRef.current
    if (!el) return
    const onScroll = () => {
      stickBottom.current = isNearBottom(el)
      // 贴底（含装不满）只跟最新；离开底部且靠近顶才上翻。
      if (stickBottom.current) return
      if (el.scrollTop > 48) return
      void requestOlder(false)
    }
    el.addEventListener('scroll', onScroll)
    return () => el.removeEventListener('scroll', onScroll)
  }, [sessionId, requestOlder])

  useEffect(() => {
    if (!openTaskId) return
    pinHostChatSession(openTaskId)
    return () => unpinHostChatSession(openTaskId)
  }, [openTaskId])

  // 按稳定游标拉详情；直播时 lead/toolCount 变了不重拉，避免弹窗闪 Loading。
  useEffect(() => {
    if (!openId) {
      detailLoadedKeyRef.current = ''
      detailOpenIdRef.current = null
      setDetailEntry(null)
      setDetailLoading(false)
      setDetailError('')
      return
    }
    if (!openedFrom) {
      // 无 cursor 的 tip：不发请求，由下方 meta 同步补条目。
      detailLoadedKeyRef.current = detailLoadKey
      detailOpenIdRef.current = openId
      setDetailLoading(false)
      setDetailError('')
      return
    }
    if (detailLoadedKeyRef.current === detailLoadKey) return

    const switching = detailOpenIdRef.current !== openId
    const abort = new AbortController()
    if (switching) {
      detailOpenIdRef.current = openId
      setDetailEntry(null)
      setDetailLoading(true)
    }
    setDetailError('')
    void loadBotRoundUnits({
      sessionId,
      from: openedFrom,
      before: openedBefore || undefined,
      signal: abort.signal,
    })
      .then((units) => {
        if (abort.signal.aborted) return
        detailLoadedKeyRef.current = detailLoadKey
        detailOpenIdRef.current = openId
        setDetailEntry((prev) => {
          const base =
            prev?.id === openId
              ? prev
              : {
                  id: openId,
                  kind: 'bot' as const,
                  title: '',
                  lead: '',
                  outcome: '',
                  toolCount: 0,
                  recallable: false,
                  pending: false,
                  live: false,
                  at: '',
                  units: [],
                }
          return {
            ...base,
            units,
            from: openedFrom,
            before: openedBefore,
          }
        })
        setDetailLoading(false)
      })
      .catch((err) => {
        if (abort.signal.aborted) return
        setDetailError(botTimelineDetailErrorText(err))
        setDetailLoading(false)
      })
    return () => abort.abort()
  }, [openId, openedFrom, openedBefore, detailLoadKey, sessionId])

  // 只同步标题/导语等展示字段，不碰 units，避免 TimelineUnit 整树重挂。
  useEffect(() => {
    if (!openId || !opened) return
    setDetailEntry((prev) => {
      if (prev?.id === openId) {
        if (
          prev.lead === opened.lead &&
          prev.live === opened.live &&
          prev.toolCount === opened.toolCount &&
          prev.title === opened.title &&
          prev.pending === opened.pending &&
          prev.recallable === opened.recallable &&
          prev.kind === opened.kind
        ) {
          return prev
        }
        return {
          ...prev,
          kind: opened.kind,
          title: opened.title,
          lead: opened.lead,
          live: opened.live,
          toolCount: opened.toolCount,
          pending: opened.pending,
          recallable: opened.recallable,
          at: opened.at || prev.at,
        }
      }
      if (!openedFrom) {
        return { ...opened, units: opened.units || [] }
      }
      return prev
    })
  }, [
    openId,
    opened,
    openedFrom,
    opened?.kind,
    opened?.title,
    opened?.lead,
    opened?.live,
    opened?.toolCount,
    opened?.pending,
    opened?.recallable,
    opened?.at,
  ])

  return (
    <>
      <div
        ref={railRef}
        className="host-bot-timeline"
        data-session-id={sessionId}
        aria-live="polite"
        onClick={handleChatFileLinkClick}
      >
        {loading ? (
          <LoadingState className="host-bot-timeline-loading">加载中</LoadingState>
        ) : error ? (
          <EmptyState className="host-bot-timeline-empty">{botRailLoadErrorText(error)}</EmptyState>
        ) : rail.length === 0 ? (
          <EmptyState className="host-bot-timeline-empty">岗位时间线在开工后出现</EmptyState>
        ) : (
          <>
            {olderError ? (
              <div className="host-inline-error" role="alert">
                <span>{olderError}</span>
                <button
                  type="button"
                  className="host-inline-error-btn"
                  onClick={() => void loadOlder()}
                >
                  重试
                </button>
              </div>
            ) : null}
            <ol className="host-bot-im">
            {rail.map((item) => {
              if (item.kind === 'task') {
                const task = item.task
                const stopping = stoppingTaskId === task.sessionId
                const liveTask = !!task.running || stopping
                const status = taskStatus(task, stopping)
                const created = formatWakeAt(String(task.createdAt || '').trim())
                return (
                  <ImBubble
                    key={'task-' + task.sessionId}
                    align="left"
                    kindClass="is-task"
                    live={liveTask}
                    lead={taskRailLead(task)}
                    meta={footBits(['长任务', shortSessionId(task.sessionId), created])}
                    status={status}
                    onOpen={() => setOpenTaskId(task.sessionId)}
                    action={
                      liveTask ? (
                        <button
                          type="button"
                          className="host-bot-action"
                          disabled={stopping}
                          onClick={(event) => {
                            event.stopPropagation()
                            postNative({ type: 'abort', sessionId: task.sessionId })
                            onStopTask?.(task.sessionId)
                          }}
                        >
                          停止
                        </button>
                      ) : null
                    }
                  />
                )
              }
              const entry = item.entry
              const lead = railDisplayText(entry.lead)
              const when = formatWakeAt(entry.at)
              const liveStatus = entry.live
                ? { label: liveLabel || '进行中', tone: 'accent' as const }
                : null
              const pendingStatus = entry.pending
                ? { label: '发送中', tone: 'warn' as const }
                : null
              const canOpen = !!String(entry.from || '').trim() || entry.units.length > 0
              const openRound = canOpen ? () => setOpenId(entry.id) : undefined
              const recallBtn = entry.recallable ? (
                <button type="button" className="host-bot-action" onClick={recall}>
                  撤回
                </button>
              ) : null
              const toolsMeta = entry.toolCount ? entry.toolCount + ' 次工具' : ''

              if (entry.kind === 'notice') {
                return (
                  <ImBubble
                    key={entry.id}
                    align="right"
                    kindClass="is-notice"
                    lead={entry.title || '系统'}
                    outcome={lead || undefined}
                    meta={footBits([when])}
                    onOpen={openRound}
                  />
                )
              }

              if (entry.kind === 'user') {
                return (
                  <ImBubble
                    key={entry.id}
                    align="right"
                    kindClass="is-user"
                    pending={entry.pending}
                    live={entry.live}
                    lead={lead || '…'}
                    meta={footBits([when])}
                    status={pendingStatus || liveStatus}
                    onOpen={openRound}
                    action={recallBtn}
                  />
                )
              }

              const botLead =
                lead ||
                (entry.live ? liveLabel || '进行中' : '') ||
                (entry.toolCount ? '… · ' + entry.toolCount + ' 次工具' : '…')
              return (
                <ImBubble
                  key={entry.id}
                  align="left"
                  kindClass="is-bot"
                  live={entry.live}
                  pending={entry.pending}
                  lead={botLead}
                  meta={footBits([roundKindLabel(entry), when, toolsMeta])}
                  status={liveStatus || pendingStatus}
                  onOpen={openRound}
                  action={recallBtn}
                />
              )
            })}
          </ol>
          </>
        )}
      </div>
      <Modal
        open={!!opened}
        title={
          opened?.kind === 'user'
            ? '你'
            : opened?.kind === 'notice'
              ? opened.title || '系统'
              : opened?.title || '助手'
        }
        meta={opened?.lead || ''}
        onClose={() => setOpenId(null)}
        size="lg"
        dialogClassName="host-bot-detail-dialog"
        bodyClassName="host-bot-entry-body"
      >
        {detailLoading && !detailEntry ? (
          <LoadingState className="host-bot-timeline-loading">加载中</LoadingState>
        ) : detailError && !detailEntry ? (
          <EmptyState className="host-bot-timeline-empty">{detailError}</EmptyState>
        ) : detailEntry ? (
          <ChatRecallContext.Provider value={recall}>
            <HostBotEntryDetail entry={detailEntry} />
          </ChatRecallContext.Provider>
        ) : null}
      </Modal>
      <Modal
        open={!!openTaskId}
        title={openedTask?.title || '长任务'}
        meta={taskLive ? (taskView.turn === 'aborting' ? '正在停止' : '进行中') : ''}
        onClose={() => setOpenTaskId(null)}
        size="xl"
        dialogClassName="host-bot-detail-dialog"
        bodyClassName="host-bot-child-body"
      >
        {openTaskId ? (
          <HostBotChildDetail sessionId={openTaskId} migrating={migrating} />
        ) : null}
      </Modal>
    </>
  )
}
