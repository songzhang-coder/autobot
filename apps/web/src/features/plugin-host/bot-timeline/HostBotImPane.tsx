/**
 * 助手本尊 IM：
 *   1. 首次拉历史 GET /api/sessions/replay?botIm=1
 *   2. 历史落地后再订 WS，新消息只 append
 * 消息以服务端为准：历史与 WS 追加。助手流式正文不进主列。
 */
import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { handleChatFileLinkClick } from '@/features/chat/chatFileLinkClick'
import { useChatSession } from '@/features/chat/session/hooks'
import { WorkspaceMentionBody } from '@/features/chat/WorkspaceMentionBody'
import { hasWorkspaceMentions } from '@/features/chat/workspaceMentions'
import { renderTranscriptMarkdown } from '@/features/chat/ws/ChatTranscriptMarkup'
import { EmptyState, LoadingState } from '@/shared/ui'
import { workspaceOps } from '../workspaceBridge'
import { fetchBotImPage } from './botImApi'
import { botImFailureText } from './botImFailureText'
import {
  appendBotImLive,
  subscribeBotImLive,
  type BotImLiveMessage,
} from './botImLive'
import { BotImFileCard } from './botImFileCard'
import { formHandledLead, HostBotImForm, type BotFormQuestion } from './HostBotImForm'

export type BotImMedia = {
  path?: string
  url?: string
  name?: string
  mime?: string
  bytes?: number
}

export type BotImMessage = BotImLiveMessage & {
  media?: BotImMedia | null
  meta?: {
    title?: string
    callId?: string
    questions?: BotFormQuestion[] | unknown[]
    answered?: boolean
  } | null
}

/** 旧通话转写曾落在 IM；展示时滤掉。 */
function withoutVoiceBubbles(rows: BotImMessage[]): BotImMessage[] {
  return rows.filter((row) => !String(row.id || '').startsWith('voice:'))
}

function ImMarkdown({ text }: { text: string }) {
  const html = useMemo(() => renderTranscriptMarkdown(text), [text])
  if (!html) return null
  return <div className="host-bot-im-md" dangerouslySetInnerHTML={{ __html: html }} />
}

function mediaLead(msg: BotImMessage): string {
  const name = String(msg.media?.name || msg.text || '附件').trim()
  const path = String(msg.media?.path || msg.media?.url || '').trim()
  return name || path || '文件'
}

/** IM 时间：今天/昨天 HH:mm，更早则 M月D日 HH:mm。 */
export function formatImTime(raw: string, now = new Date()): string {
  const t = Date.parse(String(raw || '').trim())
  if (!Number.isFinite(t)) return ''
  const d = new Date(t)
  const pad = (n: number) => String(n).padStart(2, '0')
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  const startToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const startThat = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const dayDiff = Math.round((startToday - startThat) / 86400000)
  if (dayDiff === 0) return `今天 ${hm}`
  if (dayDiff === 1) return `昨天 ${hm}`
  if (d.getFullYear() === now.getFullYear()) return `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`
  return `${d.getFullYear()}年${d.getMonth() + 1}月${d.getDate()}日 ${hm}`
}

function useWorkspaceMediaUrl(sessionId: string, path: string, mimeHint: string) {
  const [url, setUrl] = useState('')
  const [err, setErr] = useState('')
  useEffect(() => {
    const sid = sessionId.trim()
    const p = path.trim()
    if (!sid || !p) {
      setUrl('')
      setErr('')
      return
    }
    if (/^https?:\/\//i.test(p) || p.startsWith('blob:') || p.startsWith('data:')) {
      setUrl(p)
      setErr('')
      return
    }
    let alive = true
    let objectUrl = ''
    setUrl('')
    setErr('')
    void workspaceOps
      .readBlob({ path: p }, { sessionId: sid, cwd: '' })
      .then((res) => {
        if (!alive) return
        const mime = String(res.mime || mimeHint || 'application/octet-stream')
        const blob = new Blob([res.data], { type: mime })
        objectUrl = URL.createObjectURL(blob)
        setUrl(objectUrl)
      })
      .catch((e) => {
        if (!alive) return
        setErr(botImFailureText('media', e))
      })
    return () => {
      alive = false
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    }
  }, [sessionId, path, mimeHint])
  return { url, err }
}

function ImRow({
  sessionId,
  align,
  kindClass,
  live,
  pending,
  lead,
  msgType,
  meta,
  media,
}: {
  sessionId: string
  align: 'left' | 'right' | 'center'
  kindClass?: string
  live?: boolean
  pending?: boolean
  lead: string
  msgType?: string
  meta?: string
  media?: BotImMedia | null
}) {
  const path = String(media?.path || media?.url || '').trim()
  const mime = String(media?.mime || '').toLowerCase()
  const type = String(msgType || '').toLowerCase()
  const isVideo = type === 'video' || mime.startsWith('video/')
  const isAudio = type === 'voice' || type === 'audio' || mime.startsWith('audio/')
  const isImage = type === 'image' || mime.startsWith('image/')
  const isFile = !!path && !isVideo && !isAudio && !isImage
  const needBlob = !isFile && !!path && (isImage || isVideo || isAudio)
  const { url, err } = useWorkspaceMediaUrl(sessionId, needBlob ? path : '', mime)
  const title = mediaLead({ id: '', role: '', type: type || 'file', media, text: lead })
  const showLead = !!lead && !(isImage || isVideo || isAudio || isFile)

  return (
    <li
      className={
        'host-bot-im-row is-' +
        align +
        (live ? ' is-live' : '') +
        (pending ? ' is-pending' : '') +
        (kindClass ? ' ' + kindClass : '')
      }
    >
      <div className="host-bot-im-col">
        <div className={'host-bot-im-bubble' + (live ? ' is-live' : '') + (pending ? ' is-pending' : '')}>
          {showLead ? (
            live ? (
              <span className="host-bot-im-lead">{lead}</span>
            ) : hasWorkspaceMentions(lead) ? (
              <WorkspaceMentionBody
                sessionId={sessionId}
                text={lead}
                renderText={(chunk) => <ImMarkdown text={chunk} />}
              />
            ) : (
              <ImMarkdown text={lead} />
            )
          ) : null}
          {isImage ? (
            url ? (
              <img className="host-bot-im-media" src={url} alt={title} />
            ) : (
              <span className="host-bot-im-lead">{err || title}</span>
            )
          ) : null}
          {isVideo ? (
            url ? (
              <video className="host-bot-im-media" controls src={url} />
            ) : (
              <span className="host-bot-im-lead">{err || title}</span>
            )
          ) : null}
          {isAudio ? (
            url ? (
              <audio className="host-bot-im-media" controls src={url} />
            ) : (
              <span className="host-bot-im-lead">{err || title}</span>
            )
          ) : null}
          {isFile ? <BotImFileCard path={path} name={title} bytes={media?.bytes} /> : null}
        </div>
        {meta ? (
          <div className="host-bot-im-foot">
            <span className="host-bot-im-meta">{meta}</span>
          </div>
        ) : null}
      </div>
    </li>
  )
}

export function HostBotImPane({
  sessionId,
  migrating = false,
}: {
  sessionId: string
  migrating?: boolean
}) {
  const sid = String(sessionId || '').trim()
  const view = useChatSession(sid)
  const live = view.turn !== 'idle'
  const [messages, setMessages] = useState<BotImMessage[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [olderError, setOlderError] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [nextBefore, setNextBefore] = useState('')
  const listRef = useRef<HTMLUListElement | null>(null)
  const stickBottom = useRef(true)
  /** 历史落地后才订 WS，避免和首屏 setMessages 抢。 */
  const [historyReady, setHistoryReady] = useState(false)
  const loadingOlder = useRef(false)
  const scrollAnchor = useRef<{
    prevTop: number
    prevHeight: number
    pinBottom: boolean
  } | null>(null)
  const gen = useRef(0)

  useEffect(() => {
    const my = ++gen.current
    const ac = new AbortController()
    loadingOlder.current = false
    scrollAnchor.current = null
    setHistoryReady(false)
    setMessages([])
    setLoading(true)
    setHasMore(false)
    setNextBefore('')
    setError('')
    setOlderError('')
    if (!sid) {
      setLoading(false)
      return
    }
    void fetchBotImPage({ sessionId: sid, signal: ac.signal })
      .then((page) => {
        if (my !== gen.current) return
        setMessages(withoutVoiceBubbles(page.messages as BotImMessage[]))
        setHasMore(page.hasMore)
        setNextBefore(page.nextBefore)
        setError('')
        setHistoryReady(true)
      })
      .catch((err) => {
        if (ac.signal.aborted || my !== gen.current) return
        setError(botImFailureText('history', err))
        setHistoryReady(true)
      })
      .finally(() => {
        if (my === gen.current) setLoading(false)
      })
    return () => ac.abort()
  }, [sid])

  const loadOlder = useCallback(async (): Promise<boolean> => {
    if (!sid || !hasMore || !nextBefore || loadingOlder.current || loading) return false
    loadingOlder.current = true
    setOlderError('')
    const my = gen.current
    const el = listRef.current
    if (el) {
      const nearBottom = el.scrollHeight - (el.scrollTop + el.clientHeight) <= 48
      scrollAnchor.current = {
        prevTop: el.scrollTop,
        prevHeight: el.scrollHeight,
        pinBottom: nearBottom || stickBottom.current,
      }
    }
    try {
      const page = await fetchBotImPage({ sessionId: sid, before: nextBefore })
      if (my !== gen.current) return false
      if (!page.messages.length) {
        setHasMore(false)
        setNextBefore('')
        return false
      }
      setMessages((prev) => {
        const seen = new Set(prev.map((row) => row.id))
        const older = withoutVoiceBubbles(page.messages as BotImMessage[]).filter(
          (row) => row.id && !seen.has(row.id),
        )
        return [...older, ...prev]
      })
      setHasMore(page.hasMore)
      setNextBefore(page.nextBefore)
      return true
    } catch (err) {
      scrollAnchor.current = null
      if (my === gen.current) setOlderError(botImFailureText('older', err))
      return false
    } finally {
      loadingOlder.current = false
    }
  }, [sid, hasMore, nextBefore, loading])

  useEffect(() => {
    if (!sid || !historyReady) return
    return subscribeBotImLive((sessionId, message) => {
      if (sessionId !== sid) return
      if (String(message.id || '').startsWith('voice:')) return
      setMessages((prev) => appendBotImLive(prev as BotImLiveMessage[], message) as BotImMessage[])
    })
  }, [sid, historyReady])

  useLayoutEffect(() => {
    const el = listRef.current
    if (!el) return
    const anchor = scrollAnchor.current
    if (anchor) {
      scrollAnchor.current = null
      if (anchor.pinBottom) {
        el.scrollTop = el.scrollHeight
        stickBottom.current = true
      } else {
        el.scrollTop = anchor.prevTop + Math.max(0, el.scrollHeight - anchor.prevHeight)
        stickBottom.current = el.scrollHeight - (el.scrollTop + el.clientHeight) <= 48
      }
      return
    }
    if (!stickBottom.current) return
    el.scrollTop = el.scrollHeight
  }, [messages, live])

  useLayoutEffect(() => {
    const el = listRef.current
    if (!el || loading || !hasMore || !messages.length) return
    if (el.scrollHeight > el.clientHeight + 8) return
    void loadOlder()
  }, [loading, hasMore, messages.length, loadOlder])

  useEffect(() => {
    const el = listRef.current
    if (!el) return
    const onScroll = () => {
      stickBottom.current = el.scrollHeight - (el.scrollTop + el.clientHeight) <= 48
      // 贴底（含装不满）只跟最新；离开底部且靠近顶才上翻。
      if (stickBottom.current) return
      if (el.scrollTop > 48) return
      void loadOlder()
    }
    el.addEventListener('scroll', onScroll)
    return () => el.removeEventListener('scroll', onScroll)
  }, [sid, loadOlder])

  const shown = messages.filter((row) => row.role !== 'notice')
  return (
    <div className="host-bot-im-pane">
      {loading && !messages.length ? (
        <LoadingState className="host-bot-timeline-loading">加载中</LoadingState>
      ) : null}
      {error ? <EmptyState className="host-bot-timeline-empty">{error}</EmptyState> : null}
      {!loading && !error && !shown.length && !live ? (
        <EmptyState className="host-bot-timeline-empty">在下方输入，消息会出现在这里</EmptyState>
      ) : null}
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
      <ul className="host-bot-im host-bot-im-list" ref={listRef} onClick={handleChatFileLinkClick}>
        {shown.map((msg) => {
          const timeLabel = msg.at ? formatImTime(msg.at) : ''
          if (msg.type === 'form') {
            const callId = String(msg.meta?.callId || '').trim()
            const title = String(msg.meta?.title || msg.text || '提问').trim() || '提问'
            const questions = Array.isArray(msg.meta?.questions)
              ? (msg.meta?.questions as BotFormQuestion[])
              : []
            return (
              <Fragment key={msg.id}>
                {timeLabel ? <li className="host-bot-im-time">{timeLabel}</li> : null}
                <li className="host-bot-im-row is-left is-bot is-form">
                  <div className="host-bot-im-col">
                    <div className="host-bot-im-bubble is-form">
                      {msg.meta?.answered ? (
                        <span className="host-bot-im-lead">{formHandledLead(title)}</span>
                      ) : questions.length ? (
                        <HostBotImForm
                          sessionId={sid}
                          callId={callId}
                          title={title}
                          questions={questions}
                        />
                      ) : (
                        <span className="host-bot-im-lead">{title}</span>
                      )}
                    </div>
                  </div>
                </li>
              </Fragment>
            )
          }
          const align = msg.role === 'user' ? 'right' : 'left'
          const kindClass = msg.role === 'user' ? 'is-user' : 'is-bot'
          const lead =
            msg.type === 'text' || !msg.type ? String(msg.text || '') : mediaLead(msg)
          return (
            <Fragment key={msg.id}>
              {timeLabel ? <li className="host-bot-im-time">{timeLabel}</li> : null}
              <ImRow
                sessionId={sid}
                align={align}
                kindClass={kindClass}
                lead={lead}
                msgType={msg.type}
                media={msg.type !== 'text' ? msg.media : null}
              />
            </Fragment>
          )
        })}
        {live ? <ImRow sessionId={sid} align="left" kindClass="is-bot" live lead="…" /> : null}
      </ul>
      {migrating ? <div className="host-bot-im-migrating">工作环境迁移中…</div> : null}
    </div>
  )
}
