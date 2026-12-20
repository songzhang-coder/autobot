/**
 * 单个会话的聊天记录仓：run buffer、系统消息、事件去重、事件时钟与时间线编排。
 * 只存数据并按需产出快照；广播由所属 ChatSession 负责。
 */

import type {
  ChatTimelineBlock,
  ChatTimelineMessage,
  ChatTimelineSnapshot,
} from '../timelineTypes'
import { renderTranscriptMessageMarkup } from './ChatTranscriptMarkup'
import { buildToolPairMap, extractRunPreviewText, extractSystemMessageText } from './ChatTranscriptParse'
import {
  snapshotRunUnits,
  type ChatTranscriptSnapshotRuntime,
} from './ChatTranscriptSnapshot'
import { buildOperatedPathIndex } from './operatedFilePaths'
import {
  buildMainTimelineBlocks,
  resolveTranscriptDisplayAgent,
  type TranscriptTimelineBlockRaw,
} from './ChatTranscriptTimeline'

export type { TranscriptTimelineEvent } from './ChatTranscriptTimeline'

/** conversation.delta 落盘的单条 run 消息。 */
export type TranscriptRunMessage = {
  message: unknown
  sourceAgent: string
  scheduledTrigger: boolean
  beat?: string
  ts: string
  arrivalSeq: number
  /** 回放时间游标；摘要工具展开时用 from=cursor&full=1 拉详情。 */
  cursor?: string
  /** 历史摘要条目：工具无入参/结果，展开后再补全。 */
  historySummary?: boolean
}

/** session.error / turn.terminal 失败收尾归并出的系统消息。 */
export type TranscriptSourceAgentMessage = {
  key: string
  source: string
  runId: string
  correlationId: string
  text: string
  status: 'resolved' | 'failed'
  scheduledTrigger: boolean
  ts: string
  arrivalSeq: number
}

/** 追加 Agent 消息的入参（与遗留 appendSourceAgentMessage 对齐）。 */
type AppendSourceAgentInput = {
  source?: unknown
  runId?: unknown
  correlationId?: unknown
  text?: unknown
  status?: unknown
  scheduledTrigger?: unknown
  ts?: unknown
  key?: unknown
}

/** conversation.delta 的三种 action。 */
type TranscriptDeltaAction =
  | 'message_added'
  | 'message_removed'
  | 'message_updated'
  | string

/** 聊天记录仓状态。 */
type ChatTranscriptState = {
  messagesByRun: Map<string, Array<TranscriptRunMessage | null>>
  streamByRun: Map<string, TranscriptStreamSlot>
  sourceAgentMessages: TranscriptSourceAgentMessage[]
  seenEventIds: Set<string>
  eventClock: number
}

/** 本地用户回显（发送后、服务端 delta 到达前）。 */
type TranscriptPendingEcho = {
  text: string
  sourceAgent: string
} | null

/** 某 run 上正在直播的助手正文（按 buffer index 对齐）。 */
export type TranscriptStreamSlot = {
  index: number
  text: string
}

/** buildTimeline 的视图上下文（滚动 / 回显 / loading）。 */
export type ChatTranscriptRenderView = {
  sessionId?: string
  pendingUserEcho: TranscriptPendingEcho
  /** 首个附着快照尚未写入：空时间线显示加载态。 */
  loading: boolean
  scrollToBottom: boolean
  currentAgent: string
  /** 服务端 operatedFiles：正文链化用，不再扫 transcript 工具名。 */
  operatedFiles?: string[]
}

/** 聊天记录仓：run buffer / Agent 消息 / 事件去重 / 事件时钟 / timeline 编排。 */
export class ChatTranscriptStore {
  readonly state: ChatTranscriptState = {
    messagesByRun: new Map(),
    streamByRun: new Map(),
    sourceAgentMessages: [],
    seenEventIds: new Set(),
    eventClock: 0,
  }

  private timelineRevision = 0

  /** 解析 run 展示 Agent：事件显式来源优先，main 才回退当前 Agent。 */
  private resolveRunDisplayAgent(
    runId: string,
    sourceAgent: string,
    currentAgent: string,
  ): string {
    return resolveTranscriptDisplayAgent(runId, sourceAgent, currentAgent)
  }

  /** 取（必要时新建）指定 run 的消息缓冲；空/非法 runId 归一到 main。 */
  ensureRunBuffer(runId: unknown): Array<TranscriptRunMessage | null> {
    const normalized = typeof runId === 'string' && runId ? runId : 'main'
    let buffer = this.state.messagesByRun.get(normalized)
    if (!buffer) {
      buffer = []
      this.state.messagesByRun.set(normalized, buffer)
    }
    return buffer
  }

  /** 把槽位补齐到 index，避免续聊大下标消息塞到 buffer[0]。 */
  private padThrough(
    runBuffer: Array<TranscriptRunMessage | null>,
    index: number,
  ): void {
    while (runBuffer.length <= index) {
      runBuffer.push(null)
    }
  }

  /**
   * 按 action 把 conversation.delta 落到 run buffer。
   * message_updated 保留原 arrivalSeq/ts，避免 usage 回填打乱时间线顺序。
   */
  applyConversationDelta(
    runBuffer: Array<TranscriptRunMessage | null>,
    action: TranscriptDeltaAction,
    index: number,
    runMessage: TranscriptRunMessage,
  ): void {
    if (index < 0) return
    if (action === 'message_removed') {
      if (index < runBuffer.length) {
        runBuffer.splice(index, 1)
      }
      return
    }
    if (action === 'message_added') {
      if (index <= runBuffer.length) {
        runBuffer.splice(index, 0, runMessage)
      } else {
        this.padThrough(runBuffer, index - 1)
        runBuffer.push(runMessage)
      }
      return
    }
    this.placeHistoryMessage(runBuffer, index, runMessage)
  }

  /**
   * 历史终态快照写入：按返回顺序调用即可；index 只对齐续跑槽位，不 splice。
   * 展示顺序读 ts；有服务端 ts 时保留，不用旧槽时间盖住墙钟。
   */
  placeHistoryMessage(
    runBuffer: Array<TranscriptRunMessage | null>,
    index: number,
    runMessage: TranscriptRunMessage,
  ): void {
    if (index < 0) return
    this.padThrough(runBuffer, index)
    const prev = runBuffer[index]
    if (prev && typeof prev === 'object' && prev.message) {
      if (Number.isInteger(prev.arrivalSeq)) {
        runMessage.arrivalSeq = prev.arrivalSeq
      }
      if (!(typeof runMessage.ts === 'string' && runMessage.ts.trim()) && typeof prev.ts === 'string' && prev.ts) {
        runMessage.ts = prev.ts
      }
    }
    runBuffer[index] = runMessage
  }

  /** 追加会话错误等系统消息；空文本忽略，key 缺省合成去重键。 */
  appendSourceAgentMessage(item: AppendSourceAgentInput): void {
    if (!item || typeof item !== 'object') return
    const source = typeof item.source === 'string' ? item.source : 'unknown-agent'
    const runId = typeof item.runId === 'string' ? item.runId : ''
    const correlationId =
      typeof item.correlationId === 'string' ? item.correlationId : ''
    const body = typeof item.text === 'string' ? item.text.trim() : ''
    if (!body) return
        const status = item.status === 'failed' ? 'failed' : 'resolved'
    const explicitKey = typeof item.key === 'string' && item.key ? item.key : ''
    if (
      explicitKey &&
      this.state.sourceAgentMessages.some((m) => m && m.key === explicitKey)
    ) {
      return
    }
    // 服务端失败收尾可能已把同一段可见错误作为 system 消息写进 main run buffer；
    // turn.terminal 再补一条会重复，这里按文本去重。
    if (source === 'system' && (runId === '' || runId === 'main')) {
      const mainBuffer = this.state.messagesByRun.get('main') || []
      const alreadyVisible = mainBuffer.some((entry) => {
        if (!entry || typeof entry !== 'object' || !entry.message) return false
        return extractSystemMessageText(entry.message) === body
      })
      if (alreadyVisible) return
    }
    const key =
      explicitKey ||
      source +
        '\u0000' +
        runId +
        '\u0000' +
        correlationId +
        '\u0000' +
        Date.now()
    this.state.sourceAgentMessages.push({
      key: key,
      source: source,
      runId: runId,
      correlationId: correlationId,
      text: body,
      status: status,
      scheduledTrigger: item.scheduledTrigger === true,
      ts: typeof item.ts === 'string' && item.ts ? item.ts : '',
      arrivalSeq: ++this.state.eventClock,
    })
  }

  /** 事件是否已处理过（按 sessionId\0eventId 去重）。 */
  hasSeenEvent(key: string): boolean {
    return this.state.seenEventIds.has(key)
  }

  /** 记录已处理事件。 */
  markSeenEvent(key: string): void {
    this.state.seenEventIds.add(key)
  }

  /** 写入某 run 的直播累计正文（不落历史 buffer）。 */
  setStream(runId: string, slot: { index: number; text: string }): void {
    const normalized = typeof runId === 'string' && runId ? runId : 'main'
    if (!Number.isInteger(slot.index) || slot.index < 0) return
    this.state.streamByRun.set(normalized, {
      index: slot.index,
      text: typeof slot.text === 'string' ? slot.text : '',
    })
  }

  /** 清除某 run 的全部直播层；可选只清指定 index。 */
  deleteStream(runId: string, index?: number): void {
    const normalized = typeof runId === 'string' && runId ? runId : 'main'
    if (index === undefined) {
      this.state.streamByRun.delete(normalized)
      return
    }
    const cur = this.state.streamByRun.get(normalized)
    if (cur && cur.index === index) this.state.streamByRun.delete(normalized)
  }

  liveStreamForRun(runId: string): TranscriptStreamSlot | null {
    const normalized = typeof runId === 'string' && runId ? runId : 'main'
    return this.state.streamByRun.get(normalized) ?? null
  }

  /** 递增并返回事件时钟，用于消息到达顺序。 */
  nextEventClock(): number {
    return ++this.state.eventClock
  }

  /**
   * 清空聊天记录（重新附着时由新快照整体替换）。
   */
  reset(): void {
    this.state.messagesByRun = new Map()
    this.state.streamByRun = new Map()
    this.state.sourceAgentMessages = []
    this.state.seenEventIds = new Set()
    this.state.eventClock = 0
  }

  /** 从 state 展平、排序、按 main 时间线分块（纯函数实现见 ChatTranscriptTimeline）。 */
  private buildTimelineBlocks(
    currentAgent: string,
  ): TranscriptTimelineBlockRaw[] {
    return buildMainTimelineBlocks({
      messagesByRun: this.state.messagesByRun,
      streamByRun: this.state.streamByRun,
      sourceAgentMessages: this.state.sourceAgentMessages,
      currentAgent,
    })
  }

  /** 编排 timeline 快照：空态 / 内容态。 */
  buildTimeline(
    view: ChatTranscriptRenderView,
    runtime: ChatTranscriptSnapshotRuntime,
  ): ChatTimelineSnapshot {
    const runs = this.state.messagesByRun
    const sourceAgentMessages = this.state.sourceAgentMessages
    const hasConversation = runs.size > 0 || !!view.pendingUserEcho
    const hasTimelineContent =
      hasConversation ||
      this.state.streamByRun.size > 0 ||
      sourceAgentMessages.length > 0

    if (!hasTimelineContent) {
      this.timelineRevision += 1
      return {
        mode: view.loading ? 'loading' : 'placeholder',
        blocks: [],
        pendingEcho: null,
        streams: [],
        // 执行页签 / 长任务只灌 displayUnits 时 transcript 为空，仍要保留附着滚底意图。
        scrollToBottom: view.scrollToBottom,
        revision: this.timelineRevision,
      }
    }

    const timelineBlocks = this.buildTimelineBlocks(view.currentAgent)
    const renderedToolsByRun = new Map<string, Set<string>>()
    const blockSnapshots: ChatTimelineBlock[] = []
    const knownPaths = buildOperatedPathIndex(view.operatedFiles || [])

    for (let g = 0; g < timelineBlocks.length; g++) {
      const block = timelineBlocks[g]
      const runId = block.runId
      const blockItems = block.items
      if (!blockItems.length) continue
      const defaultSourceAgent = this.resolveRunDisplayAgent(
        runId,
        block.sourceAgent,
        view.currentAgent,
      )
      const mainSegmentSuffix =
        block.segmentSeq > 1 ? ' · segment=' + block.segmentSeq : ''
      const lastBlockItem = blockItems[blockItems.length - 1]
      const previewText = extractRunPreviewText(
        lastBlockItem,
        buildToolPairMap(blockItems),
      )
      const summaryText =
        'run=' +
        runId +
        mainSegmentSuffix +
        ' · agent=' +
        defaultSourceAgent +
        ' · 消息' +
        blockItems.length
      const key = 'main:' + block.segmentSeq
      let renderedTools = renderedToolsByRun.get(runId)
      if (!renderedTools) {
        renderedTools = new Set()
        renderedToolsByRun.set(runId, renderedTools)
      }
      blockSnapshots.push({
        key: key,
        runId: runId,
        summary: summaryText,
        preview: previewText || '',
        main: true,
        scheduled: false,
        units: snapshotRunUnits(
          blockItems,
          runId,
          defaultSourceAgent,
          renderedTools,
          {
            knownPaths,
            liveStream: this.liveStreamForRun(runId),
            sessionId: view.sessionId,
          },
          this.state.messagesByRun,
          runtime,
        ),
      })
    }

    const pendingSnapshot: ChatTimelineMessage | null =
      view.pendingUserEcho && view.pendingUserEcho.text
        ? {
            kind: 'message',
            type: 'user',
            label: 'User · agent=' + view.pendingUserEcho.sourceAgent,
            text: view.pendingUserEcho.text,
            html: renderTranscriptMessageMarkup(view.pendingUserEcho.text),
            renderAsMarkdown: false,
            scheduled: false,
            pending: true,
            channelInbound: false,
          }
        : null

    this.timelineRevision += 1
    return {
      mode: 'content',
      blocks: blockSnapshots,
      pendingEcho: pendingSnapshot,
      streams: [],
      scrollToBottom: view.scrollToBottom,
      revision: this.timelineRevision,
    }
  }
}
