/**
 * 聊天记录时间线的纯函数部分（P54-B）：从 ChatTranscriptStore 抽出的展示 Agent 解析、
 * 事件比较与 main 时间线分块，便于单测且不改变原有排序/分块行为。
 */
import type {
  TranscriptRunMessage,
  TranscriptSourceAgentMessage,
  TranscriptStreamSlot,
} from './ChatTranscriptStore'

/** 时间线排序用的中间事件。 */
export type TranscriptTimelineEvent = {
  ts: string
  arrivalSeq: number
  fallbackOrder: number
  runId: string
  sourceAgent: string
  scheduledTrigger: boolean
  kind: 'conversation' | 'source'
  payload: TranscriptRunMessage | TranscriptSourceAgentMessage
  /** main run buffer 下标；直播 overlay 与槽位对齐。 */
  bufferIndex?: number
}

/** 按 run / main segment 归并后的块。 */
export type TranscriptTimelineBlockRaw = {
  runId: string
  sourceAgent: string
  items: TranscriptTimelineEvent[]
  isMainSegment: boolean
  segmentSeq: number
}

export type MainTimelineInput = {
  messagesByRun: Map<string, Array<TranscriptRunMessage | null>>
  streamByRun: Map<string, TranscriptStreamSlot>
  sourceAgentMessages: TranscriptSourceAgentMessage[]
  currentAgent: string
}

/** 解析 run 展示 Agent：事件显式来源优先，main 才回退当前 Agent。 */
export function resolveTranscriptDisplayAgent(
  runId: string,
  sourceAgent: string,
  currentAgent: string,
): string {
  const named = typeof sourceAgent === 'string' ? sourceAgent.trim() : ''
  if (named) return named
  if (runId === 'main') return currentAgent
  return 'unknown-agent'
}

/** 时间线事件排序：ts 可比时按 ts，其次 arrivalSeq，再按写入顺序。 */
export function compareTranscriptTimelineEvents(
  a: TranscriptTimelineEvent,
  b: TranscriptTimelineEvent,
): number {
  const ta = Date.parse(a.ts || '')
  const tb = Date.parse(b.ts || '')
  const hasTa = Number.isFinite(ta)
  const hasTb = Number.isFinite(tb)
  if (hasTa && hasTb && ta !== tb) return ta - tb
  if (a.arrivalSeq !== b.arrivalSeq) return a.arrivalSeq - b.arrivalSeq
  return a.fallbackOrder - b.fallbackOrder
}

/** 把已排序的事件归并为 main 段（与旧实现一致：所有 main 事件落在首个 main 段）。 */
export function groupMainTimelineBlocks(
  items: TranscriptTimelineEvent[],
): TranscriptTimelineBlockRaw[] {
  const timelineBlocks: TranscriptTimelineBlockRaw[] = []
  let mainSegmentSeq = 0
  for (let i = 0; i < items.length; i++) {
    const ev = items[i]
    const prev = timelineBlocks.length
      ? timelineBlocks[timelineBlocks.length - 1]
      : null
    if (prev && prev.isMainSegment) {
      prev.items.push(ev)
      continue
    }
    timelineBlocks.push({
      runId: 'main',
      sourceAgent: ev.sourceAgent,
      items: [ev],
      isMainSegment: true,
      segmentSeq: ++mainSegmentSeq,
    })
  }
  return timelineBlocks
}

/**
 * 从 state 展平、排序、按 main 时间线分块。
 * 只处理 main run 与 run 为 main（或空）的源消息；直播槽位只生成空正文占位事件。
 */
export function buildMainTimelineBlocks(input: MainTimelineInput): TranscriptTimelineBlockRaw[] {
  const timelineItems: TranscriptTimelineEvent[] = []
  let timelineFallbackOrder = 0
  for (const [runId, runItems] of input.messagesByRun.entries()) {
    if (runId !== 'main') continue
    const live = input.streamByRun.get(runId)
    const end = Math.max(runItems.length, live ? live.index + 1 : 0)
    for (let i = 0; i < end; i++) {
      const item = runItems[i]
      const hasMessage = !!(item && item.message)
      const streamOnly =
        !hasMessage && live && live.index === i && live.text.trim() !== ''
      if (!hasMessage && !streamOnly) continue
      const payload: TranscriptRunMessage =
        hasMessage && item
          ? item
          : {
              message: {
                type: 'assistant',
                message: { role: 'assistant', content: [{ type: 'text', text: '' }] },
              },
              sourceAgent: resolveTranscriptDisplayAgent(runId, '', input.currentAgent),
              scheduledTrigger: false,
              ts: '',
              arrivalSeq: Number.MAX_SAFE_INTEGER,
            }
      timelineItems.push({
        ts: typeof payload.ts === 'string' && payload.ts ? payload.ts : '',
        arrivalSeq: Number.isInteger(payload.arrivalSeq)
          ? payload.arrivalSeq
          : Number.MAX_SAFE_INTEGER,
        fallbackOrder: timelineFallbackOrder++,
        runId: runId,
        sourceAgent: resolveTranscriptDisplayAgent(
          runId,
          payload.sourceAgent,
          input.currentAgent,
        ),
        scheduledTrigger: payload.scheduledTrigger === true,
        kind: 'conversation',
        payload,
        bufferIndex: i,
      })
    }
  }
  for (let i = 0; i < input.sourceAgentMessages.length; i++) {
    const item = input.sourceAgentMessages[i]
    if (!item || typeof item !== 'object') continue
    const rid = typeof item.runId === 'string' && item.runId ? item.runId : 'main'
    if (rid !== 'main') continue
    timelineItems.push({
      ts: typeof item.ts === 'string' && item.ts ? item.ts : '',
      arrivalSeq: Number.isInteger(item.arrivalSeq)
        ? item.arrivalSeq
        : Number.MAX_SAFE_INTEGER,
      fallbackOrder: timelineFallbackOrder++,
      runId: 'main',
      sourceAgent: resolveTranscriptDisplayAgent('main', item.source, input.currentAgent),
      scheduledTrigger: item.scheduledTrigger === true,
      kind: 'source',
      payload: item,
    })
  }
  timelineItems.sort(compareTranscriptTimelineEvents)
  return groupMainTimelineBlocks(timelineItems)
}
