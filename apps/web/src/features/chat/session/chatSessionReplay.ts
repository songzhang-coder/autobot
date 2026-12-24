/**
 * 附着 / 回放 / 翻页 / 工具详情：会话首屏与历史分页的 HTTP 补拉，以及排队信封的释放。
 *
 * 通过 ChatSessionReplayHost 读写宿主状态；零行为变化地承接原 ChatSession 的回放方法。
 */

import { chatNotifyFacade } from '@/features/workbench/facade/ChatNotifyFacade'
import { chatWorkspaceFacade } from '@/features/workbench/facade/ChatWorkspaceFacade'
import type { ChatTimelineUnit } from '../timelineTypes'
import { parseTurnStageStartedAt } from '../turnStage'
import { chatActionError } from './chatActionError'
import { rec, str, type Envelope } from './chatSessionTypes'
import {
  applyHistoryMessagesChunked,
  fetchSessionReplayPage,
  fetchSessionReplayToolDetail,
} from '../ws/sessionReplayApi'
import type { SessionReplayHistoryMessage } from '../ws/types'
import { parseTimelineUnits, patchUnitsFromFullMessages } from '../ws/timelineUnits'
import { ChatTranscriptStore } from '../ws/ChatTranscriptStore'
import type { ChatSessionScroller } from './chatSessionScroll'

export interface ChatSessionReplayHost {
  readonly sessionId: string
  readonly transcript: ChatTranscriptStore
  readonly scroller: ChatSessionScroller
  readonly detailHydrating: Set<string>
  readonly detailHydrated: Set<string>
  getDisposed(): boolean
  getAttached(): boolean
  setAttached(value: boolean): void
  getReplaying(): boolean
  setReplaying(value: boolean): void
  bumpReplayGeneration(): number
  getReplayGeneration(): number
  getOlderAbort(): AbortController | null
  setOlderAbort(abort: AbortController | null): void
  getQueued(): Envelope[]
  getHasMore(): boolean
  setHasMore(value: boolean): void
  getNextBefore(): string
  setNextBefore(value: string): void
  getReplayHistoryEnsured(): boolean
  setReplayHistoryEnsured(value: boolean): void
  getDisplayUnits(): ChatTimelineUnit[] | null
  setDisplayUnits(units: ChatTimelineUnit[] | null): void
  flushQueued(): void
  invalidate(): void
  applyLive(raw: Envelope, afterSnapshot: boolean): void
  noteContextUsage(raw: unknown): void
  noteOperatedFiles(raw: unknown): void
  enterRunning(phase: string, toolName: string, startedAt?: number): void
  settle(): void
}

/** 展开摘要工具：按游标拉一小段全文并覆盖同 index 槽位。 */
export async function hydrateHistoryDetail(host: ChatSessionReplayHost, fromCursor: string): Promise<void> {
  const cursor = fromCursor.trim()
  if (
    !cursor ||
    !host.getAttached() ||
    host.detailHydrating.has(cursor) ||
    host.detailHydrated.has(cursor)
  ) {
    return
  }
  host.detailHydrating.add(cursor)
  try {
    const page = await fetchSessionReplayToolDetail({
      sessionId: host.sessionId,
      from: cursor,
    })
    if (!page.messages.length) {
      host.detailHydrated.add(cursor)
      return
    }
    if (host.getDisplayUnits()) {
      host.setDisplayUnits(
        patchUnitsFromFullMessages(host.getDisplayUnits() as ChatTimelineUnit[], page.messages),
      )
    } else {
      const applied = await applyHistoryMessagesChunked(page.messages, {
        shouldContinue: () => !host.getDisposed() && host.getAttached(),
        currentAgent: chatWorkspaceFacade.getUserId(),
        store: host.transcript,
      })
      if (!applied) return
    }
    host.detailHydrated.add(cursor)
    host.invalidate()
  } catch (error) {
    chatNotifyFacade.error(chatActionError('加载工具详情失败', error))
  } finally {
    host.detailHydrating.delete(cursor)
  }
}

/**
 * 执行页签 / 长任务共用：还没有后端 units 时，用 HTTP compact replay 补首屏。
 * 附着已带 units 则直接返回。
 */
export async function ensureReplayHistory(host: ChatSessionReplayHost): Promise<void> {
  if (host.getDisposed() || host.getReplaying() || host.getReplayHistoryEnsured()) return
  if (!host.getAttached()) return
  // 已与执行页签同形（附着或上次补拉已灌 units）。
  if (host.getDisplayUnits() !== null) {
    host.setReplayHistoryEnsured(true)
    return
  }
  host.setReplayHistoryEnsured(true)
  const generation = host.getReplayGeneration()
  try {
    const page = await fetchSessionReplayPage({ sessionId: host.sessionId })
    if (host.getDisposed() || generation !== host.getReplayGeneration()) {
      // 附着又来了新快照：放开标志并再补一次，避免空屏锁死。
      host.setReplayHistoryEnsured(false)
      queueMicrotask(() => {
        void ensureReplayHistory(host)
      })
      return
    }
    await replayAttach(host, page.messages, page.hasMore, page.nextBefore, page.units)
  } catch (error) {
    host.setReplayHistoryEnsured(false)
    if (host.getDisposed() || generation !== host.getReplayGeneration()) return
    chatNotifyFacade.error(chatActionError('加载会话内容失败', error))
  }
}

/**
 * 加载更早一页历史。
 * pinBottom：装不满视口自动上翻时钉住最新内容；用户滚到顶翻页则按高度差保锚点。
 */
export async function loadOlderHistory(host: ChatSessionReplayHost, opts?: { pinBottom?: boolean }): Promise<void> {
  if (!host.getHasMore() || !host.getNextBefore() || host.getReplaying() || !host.getAttached()) return
  const generation = host.getReplayGeneration()
  const abort = new AbortController()
  host.setOlderAbort(abort)
  // 贴底时（含装不满）一律钉住最新；否则按高度差保用户正在看的位置。
  const anchor = host.scroller.captureForOlder(opts?.pinBottom)
  host.setReplaying(true)
  try {
    const page = await fetchSessionReplayPage({
      sessionId: host.sessionId,
      before: host.getNextBefore(),
      signal: abort.signal,
    })
    if (generation !== host.getReplayGeneration()) return
    if (!page.messages.length && !page.units.length) {
      host.setHasMore(false)
      host.setNextBefore('')
      return
    }
    if (host.getDisplayUnits() !== null) {
      host.setDisplayUnits([...page.units, ...(host.getDisplayUnits() as ChatTimelineUnit[])])
    } else {
      const applied = await applyHistoryMessagesChunked(page.messages, {
        shouldContinue: () => generation === host.getReplayGeneration(),
        currentAgent: chatWorkspaceFacade.getUserId(),
        store: host.transcript,
      })
      if (!applied) return
    }
    host.setHasMore(page.hasMore)
    host.setNextBefore(page.nextBefore)
    host.scroller.restoreAnchor(anchor)
  } catch (error) {
    if ((error as { name?: string } | null)?.name === 'AbortError') return
    chatNotifyFacade.error(chatActionError('加载更早历史失败', error))
  } finally {
    if (generation === host.getReplayGeneration()) {
      host.setOlderAbort(null)
      host.setReplaying(false)
      host.flushQueued()
      host.invalidate()
    }
  }
}

/** 附着快照：运行态覆盖 + 历史首屏整体替换。 */
export function applySnapshot(host: ChatSessionReplayHost, payload: Record<string, unknown>): void {
  host.noteContextUsage(payload.contextUsage)
  host.noteOperatedFiles(payload.operatedFiles)
  // 新附着：允许本尊空历史上再补拉一次 units。
  host.setReplayHistoryEnsured(false)
  if (typeof payload.running === 'boolean') {
    if (payload.running) {
      host.enterRunning(
        str(payload.phase),
        str(payload.toolName),
        parseTurnStageStartedAt(payload.startedAt),
      )
    } else {
      host.settle()
    }
  }
  const history = Array.isArray(payload.items)
    ? payload.items
    : Array.isArray(payload.messages)
      ? payload.messages
      : null
  const attachUnits = Array.isArray(payload.units)
    ? parseTimelineUnits(payload.units)
    : undefined
  const hasMore = payload.hasMore === true
  // 长任务 / 执行页签同形：附着带 units 则直接灌，前端只渲染。
  if (attachUnits !== undefined) {
    host.setReplayHistoryEnsured(true)
    void replayAttach(
      host,
      (history || []) as SessionReplayHistoryMessage[],
      hasMore,
      str(payload.nextBefore),
      attachUnits,
    )
    return
  }
  // 本尊空附着，或旧服务只带 messages：先完成附着，由 ensureReplayHistory 拉 units。
  host.setAttached(true)
  host.flushQueued()
  host.invalidate()
}

export async function replayAttach(
  host: ChatSessionReplayHost,
  messages: SessionReplayHistoryMessage[],
  hasMore: boolean,
  nextBefore: string,
  units?: ChatTimelineUnit[],
): Promise<void> {
  const generation = host.bumpReplayGeneration()
  host.getOlderAbort()?.abort()
  host.setOlderAbort(null)
  host.setReplaying(true)
  host.detailHydrating.clear()
  host.detailHydrated.clear()
  host.transcript.reset()
  host.setDisplayUnits(units !== undefined ? units : null)
  host.setHasMore(false)
  host.setNextBefore('')
  try {
    // 有后端 units：列表直接展示，不写 transcript。
    if (units === undefined) {
      const applied = await applyHistoryMessagesChunked(messages, {
        shouldContinue: () => generation === host.getReplayGeneration(),
        currentAgent: chatWorkspaceFacade.getUserId(),
        store: host.transcript,
      })
      if (!applied) return
    }
    host.setHasMore(hasMore)
    host.setNextBefore(nextBefore)
  } catch (error) {
    if (generation === host.getReplayGeneration()) {
      chatNotifyFacade.error(chatActionError('历史回放失败', error))
    }
  } finally {
    if (generation === host.getReplayGeneration()) {
      host.setReplaying(false)
      host.setAttached(true)
      host.flushQueued()
      host.scroller.forceOnSend()
      host.invalidate()
    }
  }
}

/** 快照落定后按到达顺序应用排队的信封；快照已含的消息按槽位覆盖。 */
export function flushQueued(host: ChatSessionReplayHost): void {
  const queued = host.getQueued().splice(0)
  for (const raw of queued) {
    if (str(raw.type) === 'session.snapshot') {
      applySnapshot(host, rec(raw.data))
      continue
    }
    host.applyLive(raw, true)
  }
}
