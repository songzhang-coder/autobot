/**
 * transcript 的工具摘要与 tool_use ↔ tool_result 配对。
 * P55-B 从 `ChatTranscriptParse` 抽出：只做纯解析，供 run 折叠头预览与工具行复用。
 */

import { getMessageContentBlocks, type ChatMessage, type ContentBlock } from './chatTranscriptBlocks'
import type { TranscriptRunMessage, TranscriptTimelineEvent } from './ChatTranscriptStore'

/** tool_use ↔ tool_result 的配对条目。 */
export type ToolPairEntry = {
  callBlock?: ContentBlock | null
  callEv?: TranscriptTimelineEvent | null
  resultBlock?: ContentBlock | null
  resultEv?: TranscriptTimelineEvent | null
}

export type ToolPairMap = Map<string, ToolPairEntry>

/** tool 摘要单行最大展示长度。 */
const TOOL_SUMMARY_MAX_LEN = 80

/** 从 tool_use.input 提取一行摘要，优先展示用户最关心的参数字段。 */
export function toolInputSummary(input: unknown): string {
  if (!input || typeof input !== 'object') return ''
  const o = input as Record<string, unknown>
  // Shell：command 已是完整摘要，勿再拼 description/title（ACP 常二者相同）。
  // reason 优先；列表标题由 ToolRowFrame / toolListTitle 再算一遍，此处作 summary 兜底。
  if (typeof o.reason === 'string' && o.reason.trim()) {
    const reason = o.reason.replace(/\s+/g, ' ').trim()
    if (reason.length > TOOL_SUMMARY_MAX_LEN) {
      return reason.slice(0, TOOL_SUMMARY_MAX_LEN) + '…'
    }
    return reason
  }
  if (typeof o.command === 'string' && o.command.trim()) {
    const cmd = o.command.replace(/\s+/g, ' ').trim()
    if (cmd.length > TOOL_SUMMARY_MAX_LEN) {
      return cmd.slice(0, TOOL_SUMMARY_MAX_LEN) + '…'
    }
    return cmd
  }
  const parts: string[] = []
  const keys = [
    'action',
    'title',
    'nodeId',
    'pattern',
    'file_path',
    'path',
    'prompt',
    'description',
    'query',
    'url',
    'skill',
  ]
  for (let i = 0; i < keys.length; i++) {
    const v = o[keys[i]]
    if (typeof v === 'string' && v) parts.push(v)
  }
  for (const arrKey of ['args', 'files']) {
    const v = o[arrKey]
    if (Array.isArray(v) && v.every((x) => typeof x === 'string')) {
      parts.push(v.join(' '))
    }
  }
  let text = parts.join(' ').replace(/\s+/g, ' ').trim()
  if (!text) {
    try {
      text = JSON.stringify(input)
    } catch {
      text = String(input)
    }
  }
  if (text.length > TOOL_SUMMARY_MAX_LEN) {
    return text.slice(0, TOOL_SUMMARY_MAX_LEN) + '…'
  }
  return text
}

/**
 * 扫描 run 内所有事件，按 tool_use.id 与 tool_result.tool_use_id 建立配对表。
 * items 可为时间线事件（ev.payload.message）或 run buffer 行（row.message）。
 */
export function buildToolPairMap(items: unknown): ToolPairMap {
  const map: ToolPairMap = new Map()
  if (!Array.isArray(items)) return map
  for (let i = 0; i < items.length; i++) {
    const entry = items[i] as
      | (TranscriptTimelineEvent & { payload?: unknown })
      | (TranscriptRunMessage & { kind?: string })
      | null
    if (!entry || (entry as { kind?: string }).kind === 'source') continue
    const hasKind = (entry as { kind?: string }).kind !== undefined
    const row = (
      hasKind || (entry as { payload?: unknown }).payload
        ? (entry as { payload?: unknown }).payload
        : entry
    ) as { message?: unknown } | null
    const m = row && row.message ? row.message : null
    if (!m) continue
    const typed = m as ChatMessage
    const blocks = getMessageContentBlocks(m)
    if (typed.type === 'assistant') {
      for (let j = 0; j < blocks.length; j++) {
        const block = blocks[j]
        if (!block || block.type !== 'tool_use' || !block.id) continue
        const prev = map.get(block.id) || {}
        map.set(block.id, {
          callBlock: block,
          callEv: hasKind ? (entry as TranscriptTimelineEvent) : null,
          resultBlock: prev.resultBlock,
          resultEv: prev.resultEv,
        })
      }
    } else if (typed.type === 'user') {
      for (let j = 0; j < blocks.length; j++) {
        const block = blocks[j]
        if (!block || block.type !== 'tool_result' || !block.tool_use_id) continue
        const prev = map.get(block.tool_use_id) || {}
        map.set(block.tool_use_id, {
          callBlock: prev.callBlock,
          callEv: prev.callEv,
          resultBlock: block,
          resultEv: hasKind ? (entry as TranscriptTimelineEvent) : null,
        })
      }
    }
  }
  return map
}

/** 从事件中解析首个 tool_use / tool_result，供 run 预览短文案使用；摘要一律来自 tool call。 */
export function extractToolPreviewFromEvent(
  ev: TranscriptTimelineEvent,
  pairMap: ToolPairMap | null,
): string {
  if (!ev || ev.kind === 'source') return ''
  const item = ev.payload as TranscriptRunMessage | null
  const m = item && item.message ? item.message : null
  if (!m) return ''
  const blocks = getMessageContentBlocks(m)
  for (let i = 0; i < blocks.length; i++) {
    const b = blocks[i]
    if (!b) continue
    if (b.type === 'tool_use') {
      const name = b.name || 'tool'
      const sum = toolInputSummary(b.input)
      return sum ? name + ' · ' + sum : name
    }
    if (b.type === 'tool_result' && b.tool_use_id) {
      const pair = pairMap && pairMap.get ? pairMap.get(b.tool_use_id) : null
      const callBlock = pair && pair.callBlock ? pair.callBlock : null
      const name = (callBlock && callBlock.name) || 'tool'
      const sum = callBlock ? toolInputSummary(callBlock.input) : ''
      return sum ? name + ' · ' + sum : name
    }
  }
  return ''
}
