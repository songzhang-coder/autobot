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
import type { ChatTimelineUnit } from '../timelineTypes'
import {
  resolveTurnStageToolName,
  shouldRecordTurnPhase,
  type ChatTurnStage,
} from '../turnStage'
import { chatActionError } from './chatActionError'
import type {
  ToolProgressEntry,
} from '../ws/ChatTranscriptSnapshot'
import { ChatTranscriptStore } from '../ws/ChatTranscriptStore'
import {
  listOperatedOpenPaths,
  normalizeOperatedFilePaths,
} from '../ws/operatedFilePaths'
import { parseContextUsage, type ContextUsage } from '../contextUsage'
import { ChatSessionScroller, anchoredScrollTop } from './chatSessionScroll'
import { timelineFromDisplayUnits } from './chatSessionTimelineModel'
import type { TurnStatus } from './chatSessionEvents'
import {
  EMPTY_SESSION_SNAPSHOT,
  rec,
  str,
  type ChatSessionSnapshot,
  type Envelope,
  type RenderScheduler,
} from './chatSessionTypes'
import {
  markRecallable,
  recallTargetOf,
  requestSessionRecall,
} from './chatSessionRecall'
import {
  applyLiveEnvelope,
  type ChatSessionLiveHost,
} from './chatSessionLive'
import {
  applySnapshot,
  ensureReplayHistory,
  flushQueued,
  hydrateHistoryDetail,
  loadOlderHistory,
  type ChatSessionReplayHost,
} from './chatSessionReplay'

export type { TurnStatus } from './chatSessionEvents'
export type { ChatSessionSnapshot, Envelope, RenderScheduler } from './chatSessionTypes'
export { EMPTY_TIMELINE, EMPTY_SESSION_SNAPSHOT } from './chatSessionTypes'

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

  private readonly scroller = new ChatSessionScroller()
  private renderScheduled = false
  private disposed = false

  private readonly runtime = {
    isSessionTurnActive: () => this.turn !== 'idle',
    getToolProgress: (toolUseId: string) => this.toolProgress.get(toolUseId) ?? null,
    clearToolProgress: (toolUseId: string) => {
      this.toolProgress.delete(toolUseId)
    },
  }

  private detailHydrating = new Set<string>()
  /** 已请求过全文的游标：同一游标只拉一次，避免展开后 remount 连打 full=1。 */
  private detailHydrated = new Set<string>()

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
      applySnapshot(this.replayHost(), rec(raw.data))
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
    this.scroller.forceOnSend()
    this.enterRunning('loading_context', '加载上下文')
    this.invalidate()
  }

  /** 运行中纠正：只本地回显用户气泡，不改 running 状态机。 */
  echoPending(text: string): void {
    const body = text.trim()
    if (!body) return
    this.pendingEcho = { text: body, sourceAgent: chatWorkspaceFacade.getUserId() }
    this.scroller.forceOnSend()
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
      await requestSessionRecall(this.sessionId, target.index)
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
    return recallTargetOf(this.pendingEcho, this.transcript.state.messagesByRun.get('main') ?? [])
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
    return this.scroller.bind(el)
  }

  /** 展开摘要工具：按游标拉一小段全文并覆盖同 index 槽位。 */
  async hydrateHistoryDetail(fromCursor: string): Promise<void> {
    return hydrateHistoryDetail(this.replayHost(), fromCursor)
  }

  /**
   * 执行页签 / 长任务共用：还没有后端 units 时，用 HTTP compact replay 补首屏。
   * 附着已带 units 则直接返回。
   */
  async ensureReplayHistory(): Promise<void> {
    return ensureReplayHistory(this.replayHost())
  }

  /**
   * 加载更早一页历史。
   * pinBottom：装不满视口自动上翻时钉住最新内容；用户滚到顶翻页则按高度差保锚点。
   */
  async loadOlder(opts?: { pinBottom?: boolean }): Promise<void> {
    return loadOlderHistory(this.replayHost(), opts)
  }

  private applyLive(raw: Envelope, afterSnapshot: boolean): void {
    if (applyLiveEnvelope(this.liveHost(), raw, afterSnapshot)) this.invalidate()
  }

  private flushQueued(): void {
    flushQueued(this.replayHost())
  }

  private noteOperatedFiles(raw: unknown): void {
    if (!Array.isArray(raw)) return
    this.operatedFilesRaw = normalizeOperatedFilePaths(raw)
  }

  private noteContextUsage(raw: unknown): void {
    const next = parseContextUsage(raw)
    if (next) this.contextUsage = next
  }

  private liveHost(): ChatSessionLiveHost {
    return {
      sessionId: this.sessionId,
      transcript: this.transcript,
      toolProgress: this.toolProgress,
      getTurn: () => this.turn,
      setTurn: (turn) => {
        this.turn = turn
      },
      getStagePhase: () => this.stage?.phase || '',
      getDisplayUnits: () => this.displayUnits,
      setDisplayUnits: (units) => {
        this.displayUnits = units
      },
      clearPendingEcho: () => {
        this.pendingEcho = null
      },
      setRetryLabel: (label) => {
        this.retryLabel = label
      },
      noteContextUsage: (raw) => this.noteContextUsage(raw),
      setStage: (phase, toolName, startedAt) => this.setStage(phase, toolName, startedAt),
      enterRunning: (phase, toolName, startedAt) => this.enterRunning(phase, toolName, startedAt),
      settle: () => this.settle(),
      setNotice: (notice) => {
        this.notice = notice
      },
    }
  }

  private replayHost(): ChatSessionReplayHost {
    return {
      sessionId: this.sessionId,
      transcript: this.transcript,
      scroller: this.scroller,
      detailHydrating: this.detailHydrating,
      detailHydrated: this.detailHydrated,
      getDisposed: () => this.disposed,
      getAttached: () => this.attached,
      setAttached: (value) => {
        this.attached = value
      },
      getReplaying: () => this.replaying,
      setReplaying: (value) => {
        this.replaying = value
      },
      bumpReplayGeneration: () => {
        this.replayGeneration += 1
        return this.replayGeneration
      },
      getReplayGeneration: () => this.replayGeneration,
      getOlderAbort: () => this.olderAbort,
      setOlderAbort: (abort) => {
        this.olderAbort = abort
      },
      getQueued: () => this.queued,
      getHasMore: () => this.hasMore,
      setHasMore: (value) => {
        this.hasMore = value
      },
      getNextBefore: () => this.nextBefore,
      setNextBefore: (value) => {
        this.nextBefore = value
      },
      getReplayHistoryEnsured: () => this.replayHistoryEnsured,
      setReplayHistoryEnsured: (value) => {
        this.replayHistoryEnsured = value
      },
      getDisplayUnits: () => this.displayUnits,
      setDisplayUnits: (units) => {
        this.displayUnits = units
      },
      flushQueued: () => this.flushQueued(),
      invalidate: () => this.invalidate(),
      applyLive: (raw, afterSnapshot) => this.applyLive(raw, afterSnapshot),
      noteContextUsage: (raw) => this.noteContextUsage(raw),
      noteOperatedFiles: (raw) => this.noteOperatedFiles(raw),
      enterRunning: (phase, toolName, startedAt) => this.enterRunning(phase, toolName, startedAt),
      settle: () => this.settle(),
    }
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
    const { force, stick } = this.scroller.consumeIntent()
    const base = this.transcript.buildTimeline(
      {
        sessionId: this.sessionId,
        pendingUserEcho: this.pendingEcho,
        loading: !this.attached,
        scrollToBottom: force || stick,
        currentAgent: chatWorkspaceFacade.getUserId(),
        operatedFiles: this.operatedFilesRaw,
      },
      this.runtime,
    )
    const timeline =
      this.displayUnits !== null
        ? timelineFromDisplayUnits(base, this.displayUnits, this.attached)
        : base
    markRecallable(timeline, {
      recalling: this.recalling,
      attached: this.attached,
      hasTarget: this.recallTarget() !== null,
      pendingEcho: this.pendingEcho,
    })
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
    const anchor = this.scroller.takeAnchor()
    const el = this.scroller.element
    if (anchor && el) {
      this.schedule(() => {
        el.scrollTop = anchoredScrollTop(anchor, el.scrollHeight)
      })
    }
  }
}
