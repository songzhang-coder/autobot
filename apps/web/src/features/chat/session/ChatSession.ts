/**
 * 单个会话的前端状态：时间线、回合状态机、工具进度、附着回放与滚动。
 *
 * 只吃本会话的信封（由 chatSessions 按 sessionId 分发），状态互不串扰。
 * 回合状态按信封到达顺序推进，网关按会话串行推送：
 *   本地发送 / 非 idle 的 turn.progress → running；
 *   aborting → aborting；
 *   turn.terminal / idle / session.error → idle；
 *   附着 session.snapshot 的 running 字段覆盖当前状态。
 */

import { chatNotifyFacade } from '@/features/workbench/facade/ChatNotifyFacade'
import { chatWorkspaceFacade } from '@/features/workbench/facade/ChatWorkspaceFacade'
import type {
  ChatTimelineMessage,
  ChatTimelineSnapshot,
  ChatTimelineUnit,
} from '../timelineTypes'
import {
  resolveTurnStageToolName,
  shouldRecordTurnPhase,
  type ChatTurnStage,
  parseTurnStageStartedAt,
} from '../turnStage'
import { parseApiResponse } from '@/shared/api'
import { sessionApiUrl } from '@/shared/sessionApiUrl'
import { chatActionError } from './chatActionError'
import { findRecallTarget, shouldShowWsUserMessage } from '../ws/ChatTranscriptParse'
import type {
  ChatTranscriptSnapshotRuntime,
  ToolProgressEntry,
} from '../ws/ChatTranscriptSnapshot'
import {
  ChatTranscriptStore,
  type TranscriptRunMessage,
} from '../ws/ChatTranscriptStore'
import {
  listOperatedOpenPaths,
  normalizeOperatedFilePaths,
} from '../ws/operatedFilePaths'
import {
  applyHistoryMessagesChunked,
  fetchSessionReplayPage,
  fetchSessionReplayToolDetail,
} from '../ws/sessionReplayApi'
import type { SessionReplayHistoryMessage } from '../ws/types'
import {
  appendLiveMessageToUnits,
  parseTimelineUnits,
  patchUnitsFromFullMessages,
} from '../ws/timelineUnits'
import { parseContextUsage, type ContextUsage } from '../contextUsage'
import {
  parseBashProgressMessage,
  parseToolProgressPayload,
  resolveProgressAction,
  resolveSessionErrorOutcome,
  resolveTerminalOutcome,
  type TurnStatus,
} from './chatSessionEvents'

export type { TurnStatus } from './chatSessionEvents'

/** 会话对外快照：React 只读这一份。 */
export type ChatSessionSnapshot = {
  turn: TurnStatus
  /** 状态行：当前阶段与开始时间；idle 时为 null。 */
  stage: ChatTurnStage | null
  /** API 重试中的提示（`重试 n/m`）。 */
  retryLabel: string
  /** 回合结束后的提示（中断 / 失败 / 发送失败）。 */
  notice: string
  /** 最近一次 Context 占用（圆环 / 百分比按钮）。 */
  contextUsage: ContextUsage | null
  /** 本会话文件编辑工具改过的路径（服务端 operatedFiles；正文链化用）。 */
  operatedFiles: string[]
  /** 还有更早历史可翻页（装不满视口时继续上翻）。 */
  hasMoreHistory: boolean
  timeline: ChatTimelineSnapshot
}

export type Envelope = Record<string, unknown>

/** 调度下一次渲染；页面用 requestAnimationFrame，测试可同步执行。 */
export type RenderScheduler = (fn: () => void) => void

type AutoScrollMode = 'STICKY_BOTTOM' | 'DETACHED' | 'FORCE_ON_SEND'

function str(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

function rec(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
}

function isNearBottom(el: HTMLElement | null): boolean {
  if (!el) return true
  return el.scrollHeight - (el.scrollTop + el.clientHeight) <= 24
}

export const EMPTY_TIMELINE: ChatTimelineSnapshot = {
  mode: 'loading',
  blocks: [],
  pendingEcho: null,
  streams: [],
  scrollToBottom: false,
  revision: 0,
}

export const EMPTY_SESSION_SNAPSHOT: ChatSessionSnapshot = {
  turn: 'idle',
  stage: null,
  retryLabel: '',
  notice: '',
  contextUsage: null,
  operatedFiles: [],
  hasMoreHistory: false,
  timeline: EMPTY_TIMELINE,
}

export class ChatSession {
  readonly transcript = new ChatTranscriptStore()
  private snapshot: ChatSessionSnapshot = EMPTY_SESSION_SNAPSHOT

  private turn: TurnStatus = 'idle'
  private stage: ChatTurnStage | null = null
  private retryLabel = ''
  private notice = ''
  private contextUsage: ContextUsage | null = null
  /** 服务端下发的本会话改动路径原文（ACP edit/write/delete / content.diff）。 */
  private operatedFilesRaw: string[] = []
  private readonly toolProgress = new Map<string, ToolProgressEntry>()
  private pendingEcho: { text: string; sourceAgent: string } | null = null
  /** 撤回请求进行中：期间不再提供撤回入口。 */
  private recalling = false

  /** 已写入过附着快照；之前到达的信封排队，等快照落定后按序应用。 */
  private attached = false
  /** 正在写入附着快照或更早一页历史；期间实时信封排队。 */
  private replaying = false
  private replayGeneration = 0
  private olderAbort: AbortController | null = null
  private readonly queued: Envelope[] = []
  private hasMore = false
  private nextBefore = ''
  /** 已为该会话补拉过 HTTP replay（或附着已带 units），避免重复整页替换。 */
  private replayHistoryEnsured = false
  /**
   * 后端聚合的列表 units；非 null 时 render 直接用它（执行页签 / 长任务同形）。
   * null：尚无 units，ensureReplayHistory 会补拉。
   */
  private displayUnits: ChatTimelineUnit[] | null = null

  private scrollEl: HTMLElement | null = null
  private autoScroll: AutoScrollMode = 'STICKY_BOTTOM'
  private scrollAnchor: {
    prevHeight: number
    prevTop: number
    /** 装不满视口自动上翻时钉在底部，避免高度补偿把最新内容顶出视口。 */
    pinBottom?: boolean
  } | null = null
  private renderScheduled = false
  private disposed = false

  private readonly runtime: ChatTranscriptSnapshotRuntime = {
    isSessionTurnActive: () => this.turn !== 'idle',
    getToolProgress: (toolUseId) => this.toolProgress.get(toolUseId) ?? null,
    clearToolProgress: (toolUseId) => {
      this.toolProgress.delete(toolUseId)
    },
  }

  constructor(
    readonly sessionId: string,
    private readonly onChange: (session: ChatSession) => void,
    private readonly schedule: RenderScheduler,
    private readonly now: () => number = Date.now,
  ) {}

  getSnapshot(): ChatSessionSnapshot {
    return this.snapshot
  }

  isRunning(): boolean {
    return this.turn !== 'idle'
  }

  /** 本会话的一条下行信封。 */
  apply(raw: Envelope): void {
    if (this.disposed) return
    if (str(raw.type) === 'session.snapshot') {
      this.applySnapshot(rec(raw.data))
      return
    }
    if (this.replaying || !this.attached) {
      this.queued.push(raw)
      return
    }
    this.applyLive(raw, false)
  }

  /**
   * 用户在本会话发出一条消息：进入 running。
   * echo 默认记进 pendingEcho，供消息落库前撤回；会话列等服务端消息再画。
   */
  beginTurn(text: string, opts?: { echo?: boolean }): void {
    const body = text.trim()
    if (!body) return
    if (opts?.echo !== false) {
      this.pendingEcho = { text: body, sourceAgent: chatWorkspaceFacade.getUserId() }
    }
    this.autoScroll = 'FORCE_ON_SEND'
    this.enterRunning('loading_context', '加载上下文')
    this.invalidate()
  }

  /** 运行中纠正：只本地回显用户气泡，不改 running 状态机。 */
  echoPending(text: string): void {
    const body = text.trim()
    if (!body) return
    this.pendingEcho = { text: body, sourceAgent: chatWorkspaceFacade.getUserId() }
    this.autoScroll = 'FORCE_ON_SEND'
    this.invalidate()
  }

  /** 发送失败或网关拒绝：回合收口并给出提示。 */
  fail(message: string): void {
    this.settle()
    this.pendingEcho = null
    this.notice = message.trim() || '发送失败'
    this.invalidate()
  }

  /**
   * 撤回最近一轮用户输入：服务端停下本轮，把它及其后的消息移出时间线与模型上下文（经 message_removed 推回）。
   * 成功时返回回填到输入框的文字。
   */
  async recall(): Promise<string | null> {
    const target = this.recallTarget()
    if (!target || this.recalling) return null
    this.recalling = true
    this.invalidate()
    try {
      const res = await fetch(sessionApiUrl('/api/sessions/recall', this.sessionId), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ index: target.index }),
      })
      await parseApiResponse(res)
      this.settle()
      this.pendingEcho = null
      this.notice = ''
      return target.text
    } catch (error) {
      chatNotifyFacade.error(chatActionError('撤回失败', error))
      return null
    } finally {
      this.recalling = false
      this.invalidate()
    }
  }

  /** 撤回目标：尚未进入时间线的本地回显为 index -1，否则取 main run 最近一轮用户输入。 */
  private recallTarget(): { index: number; text: string } | null {
    if (this.pendingEcho) return { index: -1, text: this.pendingEcho.text }
    return findRecallTarget(this.transcript.state.messagesByRun.get('main') ?? [])
  }

  /** 在快照里给最近一条用户消息挂上撤回入口。 */
  private markRecallable(timeline: ChatTimelineSnapshot): void {
    if (this.recalling || !this.attached || !this.recallTarget()) return
    const users = timeline.blocks
      .flatMap((block) => block.units)
      .filter((unit): unit is ChatTimelineMessage => unit.kind === 'message' && unit.type === 'user')
    const last = timeline.pendingEcho ?? users[users.length - 1]
    if (last) last.recallable = true
  }

  /** 连接断开：下一次附着快照到达前，新信封先排队。 */
  detach(): void {
    this.attached = false
  }

  /** 释放：作废进行中的回放，不再接收信封。 */
  dispose(): void {
    this.disposed = true
    this.replayGeneration += 1
    this.olderAbort?.abort()
    this.olderAbort = null
    this.queued.length = 0
  }

  /** 绑定聊天滚动容器：离开底部后不再强制跟随新消息。 */
  bindScroll(el: HTMLElement): () => void {
    this.scrollEl = el
    const onScroll = () => {
      if (this.autoScroll === 'FORCE_ON_SEND') return
      this.autoScroll = isNearBottom(el) ? 'STICKY_BOTTOM' : 'DETACHED'
    }
    el.addEventListener('scroll', onScroll)
    return () => {
      el.removeEventListener('scroll', onScroll)
      if (this.scrollEl === el) this.scrollEl = null
    }
  }

  private detailHydrating = new Set<string>()
  /** 已请求过全文的游标：同一游标只拉一次，避免展开后 remount 连打 full=1。 */
  private detailHydrated = new Set<string>()

  /** 展开摘要工具：按游标拉一小段全文并覆盖同 index 槽位。 */
  async hydrateHistoryDetail(fromCursor: string): Promise<void> {
    const cursor = fromCursor.trim()
    if (
      !cursor ||
      !this.attached ||
      this.detailHydrating.has(cursor) ||
      this.detailHydrated.has(cursor)
    ) {
      return
    }
    this.detailHydrating.add(cursor)
    try {
      const page = await fetchSessionReplayToolDetail({
        sessionId: this.sessionId,
        from: cursor,
      })
      if (!page.messages.length) {
        this.detailHydrated.add(cursor)
        return
      }
      if (this.displayUnits) {
        this.displayUnits = patchUnitsFromFullMessages(
          this.displayUnits,
          page.messages,
        )
      } else {
        const applied = await applyHistoryMessagesChunked(page.messages, {
          shouldContinue: () => !this.disposed && this.attached,
          currentAgent: chatWorkspaceFacade.getUserId(),
          store: this.transcript,
        })
        if (!applied) return
      }
      this.detailHydrated.add(cursor)
      this.invalidate()
    } catch (error) {
      chatNotifyFacade.error(chatActionError('加载工具详情失败', error))
    } finally {
      this.detailHydrating.delete(cursor)
    }
  }

  /**
   * 执行页签 / 长任务共用：还没有后端 units 时，用 HTTP compact replay 补首屏。
   * 附着已带 units 则直接返回。
   */
  async ensureReplayHistory(): Promise<void> {
    if (this.disposed || this.replaying || this.replayHistoryEnsured) return
    if (!this.attached) return
    // 已与执行页签同形（附着或上次补拉已灌 units）。
    if (this.displayUnits !== null) {
      this.replayHistoryEnsured = true
      return
    }
    this.replayHistoryEnsured = true
    const generation = this.replayGeneration
    try {
      const page = await fetchSessionReplayPage({ sessionId: this.sessionId })
      if (this.disposed || generation !== this.replayGeneration) {
        // 附着又来了新快照：放开标志并再补一次，避免空屏锁死。
        this.replayHistoryEnsured = false
        queueMicrotask(() => {
          void this.ensureReplayHistory()
        })
        return
      }
      await this.replayAttach(
        page.messages,
        page.hasMore,
        page.nextBefore,
        page.units,
      )
    } catch (error) {
      this.replayHistoryEnsured = false
      if (this.disposed || generation !== this.replayGeneration) return
      chatNotifyFacade.error(chatActionError('加载会话内容失败', error))
    }
  }

  /**
   * 加载更早一页历史。
   * pinBottom：装不满视口自动上翻时钉住最新内容；用户滚到顶翻页则按高度差保锚点。
   */
  async loadOlder(opts?: { pinBottom?: boolean }): Promise<void> {
    if (!this.hasMore || !this.nextBefore || this.replaying || !this.attached) return
    const generation = this.replayGeneration
    const abort = new AbortController()
    this.olderAbort = abort
    const el = this.scrollEl
    // 贴底时（含装不满）一律钉住最新；否则按高度差保用户正在看的位置。
    const pinBottom = opts?.pinBottom === true || isNearBottom(el)
    const anchor = {
      prevHeight: el?.scrollHeight || 0,
      prevTop: el?.scrollTop || 0,
      pinBottom,
    }
    this.replaying = true
    try {
      const page = await fetchSessionReplayPage({
        sessionId: this.sessionId,
        before: this.nextBefore,
        signal: abort.signal,
      })
      if (generation !== this.replayGeneration) return
      if (!page.messages.length && !page.units.length) {
        this.hasMore = false
        this.nextBefore = ''
        return
      }
      if (this.displayUnits !== null) {
        this.displayUnits = [...page.units, ...this.displayUnits]
      } else {
        const applied = await applyHistoryMessagesChunked(page.messages, {
          shouldContinue: () => generation === this.replayGeneration,
          currentAgent: chatWorkspaceFacade.getUserId(),
          store: this.transcript,
        })
        if (!applied) return
      }
      this.hasMore = page.hasMore
      this.nextBefore = page.nextBefore
      this.scrollAnchor = anchor
    } catch (error) {
      if ((error as { name?: string } | null)?.name === 'AbortError') return
      chatNotifyFacade.error(chatActionError('加载更早历史失败', error))
    } finally {
      if (generation === this.replayGeneration) {
        this.olderAbort = null
        this.replaying = false
        this.flushQueued()
        this.invalidate()
      }
    }
  }

  /** 附着快照：运行态覆盖 + 历史首屏整体替换。 */
  private applySnapshot(payload: Record<string, unknown>): void {
    this.noteContextUsage(payload.contextUsage)
    this.noteOperatedFiles(payload.operatedFiles)
    // 新附着：允许本尊空历史上再补拉一次 units。
    this.replayHistoryEnsured = false
    if (typeof payload.running === 'boolean') {
      if (payload.running) {
        this.enterRunning(
          str(payload.phase),
          str(payload.toolName),
          parseTurnStageStartedAt(payload.startedAt),
        )
      } else {
        this.settle()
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
      this.replayHistoryEnsured = true
      void this.replayAttach(
        (history || []) as SessionReplayHistoryMessage[],
        hasMore,
        str(payload.nextBefore),
        attachUnits,
      )
      return
    }
    // 本尊空附着，或旧服务只带 messages：先完成附着，由 ensureReplayHistory 拉 units。
    this.attached = true
    this.flushQueued()
    this.invalidate()
  }

  private noteOperatedFiles(raw: unknown): void {
    if (!Array.isArray(raw)) return
    this.operatedFilesRaw = normalizeOperatedFilePaths(raw)
  }

  private noteContextUsage(raw: unknown): void {
    const next = parseContextUsage(raw)
    if (next) this.contextUsage = next
  }

  private async replayAttach(
    messages: SessionReplayHistoryMessage[],
    hasMore: boolean,
    nextBefore: string,
    units?: ChatTimelineUnit[],
  ): Promise<void> {
    this.replayGeneration += 1
    const generation = this.replayGeneration
    this.olderAbort?.abort()
    this.olderAbort = null
    this.replaying = true
    this.detailHydrating.clear()
    this.detailHydrated.clear()
    this.transcript.reset()
    this.displayUnits = units !== undefined ? units : null
    this.hasMore = false
    this.nextBefore = ''
    try {
      // 有后端 units：列表直接展示，不写 transcript。
      if (units === undefined) {
        const applied = await applyHistoryMessagesChunked(messages, {
          shouldContinue: () => generation === this.replayGeneration,
          currentAgent: chatWorkspaceFacade.getUserId(),
          store: this.transcript,
        })
        if (!applied) return
      }
      this.hasMore = hasMore
      this.nextBefore = nextBefore
    } catch (error) {
      if (generation === this.replayGeneration) {
        chatNotifyFacade.error(chatActionError('历史回放失败', error))
      }
    } finally {
      if (generation === this.replayGeneration) {
        this.replaying = false
        this.attached = true
        this.flushQueued()
        this.autoScroll = 'FORCE_ON_SEND'
        this.invalidate()
      }
    }
  }

  /** 快照落定后按到达顺序应用排队的信封；快照已含的消息按槽位覆盖。 */
  private flushQueued(): void {
    const queued = this.queued.splice(0)
    for (const raw of queued) {
      if (str(raw.type) === 'session.snapshot') {
        this.applySnapshot(rec(raw.data))
        continue
      }
      this.applyLive(raw, true)
    }
  }

  private applyLive(raw: Envelope, afterSnapshot: boolean): void {
    const eventId = str(raw.eventId)
    if (eventId) {
      if (this.transcript.hasSeenEvent(eventId)) return
      this.transcript.markSeenEvent(eventId)
    }
    const payload = rec(raw.data)
    const runId = str(raw.runId) || 'main'
    switch (str(raw.type)) {
      case 'item.started':
        this.noteContextUsage(payload.contextUsage)
        this.applyItemStarted(raw, payload, runId, afterSnapshot)
        break
      case 'item.delta':
        this.applyItemDelta(payload, runId)
        break
      case 'item.completed':
        this.noteContextUsage(payload.contextUsage)
        this.applyItemCompleted(raw, payload, runId, afterSnapshot)
        break
      case 'item.removed':
        this.applyItemRemoved(payload, runId)
        break
      case 'turn.progress':
        if (runId !== 'main') return
        this.noteContextUsage(payload.contextUsage)
        this.applyProgress(payload)
        break
      case 'tool.progress':
        if (!this.applyToolProgress(payload)) return
        break
      case 'turn.terminal':
        this.noteContextUsage(payload.contextUsage)
        this.applyTerminal(payload, runId)
        break
      case 'session.error':
        this.applySessionError(payload, runId, eventId)
        break
      case 'run.lifecycle':
        this.applyLifecycle(payload)
        return
      default:
        return
    }
    this.invalidate()
  }

  private buildRunMessage(raw: Envelope, payload: Record<string, unknown>, message: unknown): TranscriptRunMessage {
    const store = this.transcript
    return {
      message,
      sourceAgent: str(raw.agent_name) || chatWorkspaceFacade.getUserId(),
      scheduledTrigger: payload.scheduledTrigger === true,
      beat: str(payload.beat),
      ts: str(raw.ts),
      arrivalSeq: store.nextEventClock(),
    }
  }

  private applyItemStarted(
    raw: Envelope,
    payload: Record<string, unknown>,
    runId: string,
    afterSnapshot: boolean,
  ): void {
    const message = payload.message
    if (message == null) return
    const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
    if (index < 0) return
    const store = this.transcript
    const runMessage = this.buildRunMessage(raw, payload, message)
    const buffer = store.ensureRunBuffer(runId)
    if (afterSnapshot && buffer[index]) {
      store.placeHistoryMessage(buffer, index, runMessage)
    } else {
      store.applyConversationDelta(buffer, 'message_added', index, runMessage)
    }
    // started 不写 displayUnits：completed 还会来一次，写两次会成对重复。
    this.afterItemMessage(message, runId, false)
  }

  private applyItemDelta(payload: Record<string, unknown>, runId: string): void {
    const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
    if (index < 0) return
    const text = typeof payload.text === 'string' ? payload.text : ''
    this.transcript.setStream(runId, { index, text })
  }

  private applyItemCompleted(
    raw: Envelope,
    payload: Record<string, unknown>,
    runId: string,
    afterSnapshot: boolean,
  ): void {
    const message = payload.message
    if (message == null) return
    const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
    if (index < 0) return
    const store = this.transcript
    const runMessage = this.buildRunMessage(raw, payload, message)
    const buffer = store.ensureRunBuffer(runId)
    if (afterSnapshot && buffer[index]) {
      store.placeHistoryMessage(buffer, index, runMessage)
    } else {
      store.placeHistoryMessage(buffer, index, runMessage)
    }
    store.deleteStream(runId, index)
    this.afterItemMessage(message, runId, true)
  }

  private applyItemRemoved(payload: Record<string, unknown>, runId: string): void {
    const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
    if (index < 0) return
    const store = this.transcript
    const buffer = store.ensureRunBuffer(runId)
    store.applyConversationDelta(buffer, 'message_removed', index, {
      message: null,
      sourceAgent: '',
      scheduledTrigger: false,
      ts: '',
      arrivalSeq: store.nextEventClock(),
    })
    store.deleteStream(runId, index)
  }

  private afterItemMessage(
    message: unknown,
    runId: string,
    appendDisplayUnits: boolean,
  ): void {
    const msg = rec(message)
    if (msg.type === 'user' && shouldShowWsUserMessage(message)) {
      this.pendingEcho = null
    }
    if (appendDisplayUnits && this.displayUnits !== null) {
      this.displayUnits = appendLiveMessageToUnits(this.displayUnits, message, {
        sessionId: this.sessionId,
      })
    }
    if (this.turn !== 'running') return
    this.applyBashProgress(msg)
    if (runId === 'main' && msg.type === 'system' && msg.subtype === 'api_error') {
      const attempt = Number.isFinite(msg.retryAttempt) ? Number(msg.retryAttempt) : 0
      const max = Number.isFinite(msg.maxRetries) ? Number(msg.maxRetries) : 10
      this.retryLabel = `重试 ${attempt}/${max}`
    }
  }

  /** conversation 里的 bash / powershell 进度消息：点亮对应工具行。 */
  private applyBashProgress(msg: Record<string, unknown>): void {
    const parsed = parseBashProgressMessage(msg)
    if (!parsed) return
    this.toolProgress.set(parsed.toolUseId, parsed.entry)
    // 兜底：任意非 idle 阶段都把状态行抬到执行工具（ACP 漏推 turn.progress 时仍准确）。
    if (this.turn === 'running') {
      this.setStage('executing_tools', parsed.toolName)
    }
  }

  private applyProgress(payload: Record<string, unknown>): void {
    const action = resolveProgressAction(this.turn, this.stage?.phase || '', payload)
    switch (action.kind) {
      case 'settle':
        this.settle()
        return
      case 'aborting':
        this.turn = 'aborting'
        this.setStage('aborting', '')
        return
      case 'run':
        this.enterRunning(action.phase, action.toolName, action.startedAt)
        return
      default:
        return
    }
  }

  private applyToolProgress(payload: Record<string, unknown>): boolean {
    if (this.turn !== 'running') return false
    const parsed = parseToolProgressPayload(payload)
    if (!parsed) return false
    this.toolProgress.set(parsed.toolUseId, parsed.entry)
    // 状态行权威本应是 turn.progress；tool.progress 作兜底，避免卡在思考中/调用模型。
    this.setStage('executing_tools', parsed.toolName)
    return true
  }

  private applyTerminal(payload: Record<string, unknown>, runId: string): void {
    const store = this.transcript
    store.deleteStream(runId)
    const outcome = resolveTerminalOutcome(payload)
    if (runId !== 'main') return
    this.settle()
    if (outcome.status !== 'failed') {
      this.notice = ''
      return
    }
    if (outcome.aborted) {
      this.notice = outcome.notice
      return
    }
    if (outcome.message) {
      this.transcript.appendSourceAgentMessage({
        source: 'system',
        runId: 'main',
        correlationId: '',
        status: 'failed',
        text: outcome.message,
      })
    }
    this.notice = outcome.notice
  }

  private applySessionError(
    payload: Record<string, unknown>,
    runId: string,
    eventId: string,
  ): void {
    const outcome = resolveSessionErrorOutcome(runId, payload)
    if (outcome.text && !outcome.benign) {
      this.transcript.appendSourceAgentMessage({
        source: 'system',
        runId,
        correlationId: '',
        status: 'failed',
        text: outcome.text,
        key: eventId,
      })
    }
    if (runId !== 'main') return
    this.settle()
    this.notice = outcome.notice
  }

  private applyLifecycle(payload: Record<string, unknown>): void {
    if (payload.state !== 'console') return
    const text = str(payload.message)
    if (!text) return
    const level = str(payload.level).toLowerCase()
    if (level === 'warn') chatNotifyFacade.warn(text)
    if (level === 'error') chatNotifyFacade.error(text)
  }

  private enterRunning(phase: string, toolName: string, startedAt = 0): void {
    if (this.turn !== 'running') {
      this.turn = 'running'
      this.notice = ''
      this.retryLabel = ''
    }
    this.setStage(phase, toolName, startedAt)
  }

  private setStage(phase: string, toolName: string, startedAt = 0): void {
    if (!shouldRecordTurnPhase(phase)) return
    const prev = this.stage
    const tool = resolveTurnStageToolName(phase, toolName, prev?.toolName || '')
    const at = startedAt > 0 ? startedAt : this.now()
    if (prev && prev.phase === phase && prev.toolName === tool) {
      // 同阶段重连：用服务端起点纠正本地归零。
      if (startedAt > 0 && prev.startedAt !== startedAt) {
        this.stage = { startedAt, phase, toolName: tool }
      }
      return
    }
    this.stage = { startedAt: at, phase, toolName: tool }
  }

  private settle(): void {
    this.turn = 'idle'
    this.stage = null
    this.retryLabel = ''
    this.toolProgress.clear()
  }

  private invalidate(): void {
    if (this.disposed || this.replaying || this.renderScheduled) return
    this.renderScheduled = true
    this.schedule(() => this.render())
  }

  private render(): void {
    this.renderScheduled = false
    if (this.disposed) return
    const forceOnSend = this.autoScroll === 'FORCE_ON_SEND'
    const stick = this.autoScroll === 'STICKY_BOTTOM' && isNearBottom(this.scrollEl)
    const base = this.transcript.buildTimeline(
      {
        sessionId: this.sessionId,
        pendingUserEcho: this.pendingEcho,
        loading: !this.attached,
        scrollToBottom: forceOnSend || stick,
        currentAgent: chatWorkspaceFacade.getUserId(),
        operatedFiles: this.operatedFilesRaw,
      },
      this.runtime,
    )
    const timeline =
      this.displayUnits !== null
        ? this.timelineFromDisplayUnits(base, this.displayUnits)
        : base
    if (forceOnSend) this.autoScroll = 'STICKY_BOTTOM'
    this.markRecallable(timeline)
    this.snapshot = {
      turn: this.turn,
      stage: this.stage,
      retryLabel: this.retryLabel,
      notice: this.notice,
      contextUsage: this.contextUsage,
      operatedFiles: listOperatedOpenPaths(this.operatedFilesRaw),
      hasMoreHistory: this.hasMore,
      timeline,
    }
    this.onChange(this)
    const anchor = this.scrollAnchor
    const el = this.scrollEl
    if (anchor && el) {
      this.scrollAnchor = null
      this.schedule(() => {
        if (anchor.pinBottom) {
          el.scrollTop = el.scrollHeight
          return
        }
        el.scrollTop = anchor.prevTop + Math.max(0, el.scrollHeight - anchor.prevHeight)
      })
    }
  }

  /** 有后端 units 时直接灌进主 block，保留 pendingEcho / streams。 */
  private timelineFromDisplayUnits(
    base: ChatTimelineSnapshot,
    units: ChatTimelineUnit[],
  ): ChatTimelineSnapshot {
    const hasContent =
      units.length > 0 || !!base.pendingEcho || base.streams.length > 0
    return {
      mode: !this.attached
        ? 'loading'
        : hasContent
          ? 'content'
          : 'placeholder',
      blocks: units.length
        ? [
            {
              key: 'main:1',
              runId: 'main',
              summary: '',
              preview: '',
              main: true,
              scheduled: false,
              units,
            },
          ]
        : [],
      pendingEcho: base.pendingEcho,
      streams: base.streams,
      scrollToBottom: base.scrollToBottom,
      revision: base.revision,
    }
  }
}
