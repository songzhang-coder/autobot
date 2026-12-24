/**
 * 实时信封：item.* / turn.progress / tool.progress / turn.terminal / session.error / run.lifecycle。
 *
 * 通过 ChatSessionLiveHost 读写宿主状态；改变快照时返回 true，由宿主调度重渲染。
 */

import { chatNotifyFacade } from '@/features/workbench/facade/ChatNotifyFacade'
import { chatWorkspaceFacade } from '@/features/workbench/facade/ChatWorkspaceFacade'
import type { ChatTimelineUnit } from '../timelineTypes'
import { shouldShowWsUserMessage } from '../ws/ChatTranscriptParse'
import type { ToolProgressEntry } from '../ws/ChatTranscriptSnapshot'
import { ChatTranscriptStore, type TranscriptRunMessage } from '../ws/ChatTranscriptStore'
import { appendLiveMessageToUnits } from '../ws/timelineUnits'
import { rec, str, type Envelope } from './chatSessionTypes'
import {
  parseBashProgressMessage,
  parseToolProgressPayload,
  resolveProgressAction,
  resolveSessionErrorOutcome,
  resolveTerminalOutcome,
  type TurnStatus,
} from './chatSessionEvents'

export interface ChatSessionLiveHost {
  readonly sessionId: string
  readonly transcript: ChatTranscriptStore
  readonly toolProgress: Map<string, ToolProgressEntry>
  getTurn(): TurnStatus
  setTurn(turn: TurnStatus): void
  getStagePhase(): string
  getDisplayUnits(): ChatTimelineUnit[] | null
  setDisplayUnits(units: ChatTimelineUnit[] | null): void
  clearPendingEcho(): void
  setRetryLabel(label: string): void
  noteContextUsage(raw: unknown): void
  setStage(phase: string, toolName: string, startedAt?: number): void
  enterRunning(phase: string, toolName: string, startedAt?: number): void
  settle(): void
  setNotice(notice: string): void
}

/** 实时信封入口：返回 true 表示需要渲染。 */
export function applyLiveEnvelope(
  host: ChatSessionLiveHost,
  raw: Envelope,
  afterSnapshot: boolean,
): boolean {
  const eventId = str(raw.eventId)
  if (eventId) {
    if (host.transcript.hasSeenEvent(eventId)) return false
    host.transcript.markSeenEvent(eventId)
  }
  const payload = rec(raw.data)
  const runId = str(raw.runId) || 'main'
  switch (str(raw.type)) {
    case 'item.started':
      host.noteContextUsage(payload.contextUsage)
      applyItemStarted(host, raw, payload, runId, afterSnapshot)
      break
    case 'item.delta':
      applyItemDelta(host, payload, runId)
      break
    case 'item.completed':
      host.noteContextUsage(payload.contextUsage)
      applyItemCompleted(host, raw, payload, runId, afterSnapshot)
      break
    case 'item.removed':
      applyItemRemoved(host, payload, runId)
      break
    case 'turn.progress':
      if (runId !== 'main') return false
      host.noteContextUsage(payload.contextUsage)
      applyProgress(host, payload)
      break
    case 'tool.progress':
      if (!applyToolProgress(host, payload)) return false
      break
    case 'turn.terminal':
      host.noteContextUsage(payload.contextUsage)
      applyTerminal(host, payload, runId)
      break
    case 'session.error':
      applySessionError(host, payload, runId, eventId)
      break
    case 'run.lifecycle':
      applyLifecycle(payload)
      return false
    default:
      return false
  }
  return true
}

function buildRunMessage(
  host: ChatSessionLiveHost,
  raw: Envelope,
  payload: Record<string, unknown>,
  message: unknown,
): TranscriptRunMessage {
  const store = host.transcript
  return {
    message,
    sourceAgent: str(raw.agent_name) || chatWorkspaceFacade.getUserId(),
    scheduledTrigger: payload.scheduledTrigger === true,
    beat: str(payload.beat),
    ts: str(raw.ts),
    arrivalSeq: store.nextEventClock(),
  }
}

function applyItemStarted(
  host: ChatSessionLiveHost,
  raw: Envelope,
  payload: Record<string, unknown>,
  runId: string,
  afterSnapshot: boolean,
): void {
  const message = payload.message
  if (message == null) return
  const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
  if (index < 0) return
  const store = host.transcript
  const runMessage = buildRunMessage(host, raw, payload, message)
  const buffer = store.ensureRunBuffer(runId)
  if (afterSnapshot && buffer[index]) {
    store.placeHistoryMessage(buffer, index, runMessage)
  } else {
    store.applyConversationDelta(buffer, 'message_added', index, runMessage)
  }
  // started 不写 displayUnits：completed 还会来一次，写两次会成对重复。
  afterItemMessage(host, message, runId, false)
}

function applyItemDelta(host: ChatSessionLiveHost, payload: Record<string, unknown>, runId: string): void {
  const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
  if (index < 0) return
  const text = typeof payload.text === 'string' ? payload.text : ''
  host.transcript.setStream(runId, { index, text })
}

function applyItemCompleted(
  host: ChatSessionLiveHost,
  raw: Envelope,
  payload: Record<string, unknown>,
  runId: string,
  afterSnapshot: boolean,
): void {
  const message = payload.message
  if (message == null) return
  const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
  if (index < 0) return
  const store = host.transcript
  const runMessage = buildRunMessage(host, raw, payload, message)
  const buffer = store.ensureRunBuffer(runId)
  if (afterSnapshot && buffer[index]) {
    store.placeHistoryMessage(buffer, index, runMessage)
  } else {
    store.placeHistoryMessage(buffer, index, runMessage)
  }
  store.deleteStream(runId, index)
  afterItemMessage(host, message, runId, true)
}

function applyItemRemoved(host: ChatSessionLiveHost, payload: Record<string, unknown>, runId: string): void {
  const index = Number.isInteger(payload.index) ? (payload.index as number) : -1
  if (index < 0) return
  const store = host.transcript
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

function afterItemMessage(
  host: ChatSessionLiveHost,
  message: unknown,
  runId: string,
  appendDisplayUnits: boolean,
): void {
  const msg = rec(message)
  if (msg.type === 'user' && shouldShowWsUserMessage(message)) {
    host.clearPendingEcho()
  }
  const displayUnits = host.getDisplayUnits()
  if (appendDisplayUnits && displayUnits !== null) {
    host.setDisplayUnits(
      appendLiveMessageToUnits(displayUnits, message, {
        sessionId: host.sessionId,
      }),
    )
  }
  if (host.getTurn() !== 'running') return
  applyBashProgress(host, msg)
  if (runId === 'main' && msg.type === 'system' && msg.subtype === 'api_error') {
    const attempt = Number.isFinite(msg.retryAttempt) ? Number(msg.retryAttempt) : 0
    const max = Number.isFinite(msg.maxRetries) ? Number(msg.maxRetries) : 10
    host.setRetryLabel(`重试 ${attempt}/${max}`)
  }
}

/** conversation 里的 bash / powershell 进度消息：点亮对应工具行。 */
function applyBashProgress(host: ChatSessionLiveHost, msg: Record<string, unknown>): void {
  const parsed = parseBashProgressMessage(msg)
  if (!parsed) return
  host.toolProgress.set(parsed.toolUseId, parsed.entry)
  // 兜底：任意非 idle 阶段都把状态行抬到执行工具（ACP 漏推 turn.progress 时仍准确）。
  if (host.getTurn() === 'running') {
    host.setStage('executing_tools', parsed.toolName)
  }
}

function applyProgress(host: ChatSessionLiveHost, payload: Record<string, unknown>): void {
  const action = resolveProgressAction(host.getTurn(), host.getStagePhase(), payload)
  switch (action.kind) {
    case 'settle':
      host.settle()
      return
    case 'aborting':
      host.setTurn('aborting')
      host.setStage('aborting', '')
      return
    case 'run':
      host.enterRunning(action.phase, action.toolName, action.startedAt)
      return
    default:
      return
  }
}

function applyToolProgress(host: ChatSessionLiveHost, payload: Record<string, unknown>): boolean {
  if (host.getTurn() !== 'running') return false
  const parsed = parseToolProgressPayload(payload)
  if (!parsed) return false
  host.toolProgress.set(parsed.toolUseId, parsed.entry)
  // 状态行权威本应是 turn.progress；tool.progress 作兜底，避免卡在思考中/调用模型。
  host.setStage('executing_tools', parsed.toolName)
  return true
}

function applyTerminal(host: ChatSessionLiveHost, payload: Record<string, unknown>, runId: string): void {
  const store = host.transcript
  store.deleteStream(runId)
  const outcome = resolveTerminalOutcome(payload)
  if (runId !== 'main') return
  host.settle()
  if (outcome.status !== 'failed') {
    host.setNotice('')
    return
  }
  if (outcome.aborted) {
    host.setNotice(outcome.notice)
    return
  }
  if (outcome.message) {
    store.appendSourceAgentMessage({
      source: 'system',
      runId: 'main',
      correlationId: '',
      status: 'failed',
      text: outcome.message,
    })
  }
  host.setNotice(outcome.notice)
}

function applySessionError(
  host: ChatSessionLiveHost,
  payload: Record<string, unknown>,
  runId: string,
  eventId: string,
): void {
  const outcome = resolveSessionErrorOutcome(runId, payload)
  if (outcome.text && !outcome.benign) {
    host.transcript.appendSourceAgentMessage({
      source: 'system',
      runId,
      correlationId: '',
      status: 'failed',
      text: outcome.text,
      key: eventId,
    })
  }
  if (runId !== 'main') return
  host.settle()
  host.setNotice(outcome.notice)
}

function applyLifecycle(payload: Record<string, unknown>): void {
  if (payload.state !== 'console') return
  const text = str(payload.message)
  if (!text) return
  const level = str(payload.level).toLowerCase()
  if (level === 'warn') chatNotifyFacade.warn(text)
  if (level === 'error') chatNotifyFacade.error(text)
}
