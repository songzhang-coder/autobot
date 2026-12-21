/**
 * Chat transcript 纯解析。
 * 只做消息正文 / run 预览的文本解析，不依赖 marked / DOM / 运行时状态。
 * React store 与遗留副作用共用同一实现，避免双份解析逻辑漂移。
 */

import type {
  TranscriptRunMessage,
  TranscriptSourceAgentMessage,
  TranscriptTimelineEvent,
} from './ChatTranscriptStore'

import {
  getMessageContentBlocks,
  type ChatMessage,
  type ContentBlock,
} from './chatTranscriptBlocks'
import { extractToolPreviewFromEvent, type ToolPairMap } from './ChatTranscriptPreview'
import { llmApiErrorGuidanceText } from './llmApiErrorGuidance'

/** channel 入站包裹的元信息。 */
type ChannelMeta = Record<string, string>

// tool 摘要与配对实现已抽到 ChatTranscriptPreview；这里保留原导出路径，避免调用方改动。
export { getMessageContentBlocks } from './chatTranscriptBlocks'
export type { ContentBlock } from './chatTranscriptBlocks'
export type { ToolPairEntry, ToolPairMap } from './ChatTranscriptPreview'
export { buildToolPairMap, toolInputSummary } from './ChatTranscriptPreview'

/** resume 合成 assistant 占位文案，UI 不展示。 */
const WS_SYNTHETIC_ASSISTANT_TEXTS = new Set(['No response requested.'])

/** 从 message 取出 content 块数组；字符串 content 视为单段 text。 */
/** 将 content（字符串 / 块数组 / 任意对象）拼成可读纯文本 / Markdown 源。 */
export function contentToPlainText(content: unknown): string {
  if (content == null) return ''
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) {
    try {
      return JSON.stringify(content, null, 2)
    } catch {
      return String(content)
    }
  }
  const parts: string[] = []
  for (const raw of content) {
    const block = raw as ContentBlock | null
    if (!block || typeof block !== 'object') continue
    // 兼容缺 type 的 { text } 块（部分链路会丢掉 type，只保留 text）
    if (
      (block.type === 'text' || block.type == null || block.type === '') &&
      typeof block.text === 'string'
    ) {
      parts.push(block.text)
    } else if (block.type === 'thinking') {
      const th = block.thinking
      if (typeof th === 'string' && th) parts.push('\n\n*思考*\n\n' + th)
    } else if (block.type === 'tool_use') {
      const name = block.name || 'tool'
      let inp = ''
      try {
        inp = JSON.stringify(block.input, null, 2)
      } catch {
        inp = String(block.input)
      }
      parts.push('\n\n**`' + name + '`**\n\n```json\n' + inp.slice(0, 12000) + '\n```\n')
    } else if (block.type === 'tool_result') {
      let c = block.content
      if (typeof c !== 'string') {
        try {
          c = JSON.stringify(c, null, 2)
        } catch {
          c = String(c)
        }
      }
      parts.push('\n\n```\n' + String(c).slice(0, 8000) + '\n```\n')
    }
  }
  return parts.join('')
}

/**
 * 解析 channel 入站包裹：`<channel channel_type="demo" ...>正文</channel>`。
 * 页面只展示正文，channel 元信息用于标签行。
 */
export function unwrapChannelWrappedText(text: unknown): {
  body: string
  meta: ChannelMeta | null
} {
  const raw = typeof text === 'string' ? text : ''
  const matched = raw.match(/^<channel\s+([^>]+)>\s*([\s\S]*?)\s*<\/channel>\s*$/i)
  if (!matched) {
    return { body: raw, meta: null }
  }
  const attrs = matched[1] || ''
  const body = matched[2] != null ? String(matched[2]) : ''
  const meta: ChannelMeta = {}
  const attrRegex = /([a-zA-Z_][a-zA-Z0-9_]*)="([^"]*)"/g
  let am: RegExpExecArray | null = null
  while ((am = attrRegex.exec(attrs)) !== null) {
    meta[am[1]] = am[2]
  }
  return { body: body, meta: meta }
}

/** channel 入站消息标签：channel_type/source + agent。 */
export function formatChannelInboundLabel(meta: ChannelMeta | null): string {
  if (!meta || typeof meta !== 'object') return ''
  const parts: string[] = []
  const channelName = meta.channel_type || meta.source || ''
  if (channelName) parts.push(channelName)
  if (meta.agent) parts.push('agent=' + meta.agent)
  return parts.join(' · ')
}

/** 取用户消息原始文本：优先给定 contentBlocks，否则读 message.content。 */
export function getRawUserMessageText(
  m: unknown,
  contentBlocks: unknown,
): string {
  if (contentBlocks) {
    return contentToPlainText(contentBlocks).trim()
  }
  const msg = m as ChatMessage | null
  if (!msg || msg.type !== 'user') return ''
  const inner = msg.message
  if (inner && inner.content !== undefined) {
    return contentToPlainText(inner.content).trim()
  }
  return ''
}

/**
 * 与 messages.shouldShowUserMessage 一致：isMeta 为系统/Skill 注入，进模型但不展示。
 * channel 入站（正文含 <channel> 包裹）仍展示。
 */
export function shouldShowWsUserMessage(m: unknown): boolean {
  const msg = m as ChatMessage | null
  if (!msg || msg.type !== 'user') return false
  if (msg.isMeta === true) {
    const raw = getRawUserMessageText(m, null)
    return unwrapChannelWrappedText(raw).meta != null
  }
  return true
}

/** 用户提问的文本块；工具结果与 isMeta 注入为空串。 */
function userPromptText(m: unknown): string {
  const msg = m as ChatMessage | null
  if (!msg || msg.type !== 'user' || msg.isMeta === true) return ''
  return getMessageContentBlocks(m)
    .filter((block) => block?.type === 'text' && typeof block.text === 'string')
    .map((block) => String(block.text).trim())
    .join(' ')
    .trim()
}

const COMMAND_NAME = /<command-name>\/?([\s\S]*?)<\/command-name>/
const COMMAND_ARGS = /<command-args>([\s\S]*?)<\/command-args>/

function hasToolBlock(m: unknown): boolean {
  return getMessageContentBlocks(m).some((block) => block?.type === 'tool_use' || block?.type === 'tool_result')
}

/**
 * 撤回目标：最近一轮用户输入在 main run 的起始下标，及回填到输入框的文字。
 * 技能轮从命令卡起撤回，回填 `/name args`。最近一轮已调用工具或来自 channel 入站时不提供撤回。
 */
export function findRecallTarget(
  buffer: ReadonlyArray<{ message: unknown; scheduledTrigger?: boolean } | null>,
): { index: number; text: string } | null {
  for (let i = buffer.length - 1; i >= 0; i--) {
    if (buffer[i]?.scheduledTrigger) continue
    if (hasToolBlock(buffer[i]?.message)) return null
    const text = userPromptText(buffer[i]?.message)
    if (!text) continue
    if (unwrapChannelWrappedText(text).meta) return null
    const card = i > 0 ? userPromptText(buffer[i - 1]?.message).match(COMMAND_NAME) : null
    if (!card) return { index: i, text }
    const args = userPromptText(buffer[i - 1]?.message).match(COMMAND_ARGS)
    return { index: i - 1, text: `/${card[1].trim()} ${args ? args[1].trim() : ''}`.trim() }
  }
  return null
}

/** 过滤 resume 合成 assistant 占位；空文本不展示。 */
export function shouldShowWsAssistantBody(body: unknown): boolean {
  const trimmed = typeof body === 'string' ? body.trim() : ''
  if (!trimmed) return false
  return !WS_SYNTHETIC_ASSISTANT_TEXTS.has(trimmed)
}

/** 取消息正文：user/assistant 读 message.content，system 读 content 字符串。 */
export function extractMessageBody(m: unknown): string {
  const msg = m as ChatMessage | null
  if (!msg || typeof msg !== 'object') return ''
  const t = msg.type
  if (t === 'user' || t === 'assistant') {
    const inner = msg.message
    if (inner && inner.content !== undefined) {
      const plain = contentToPlainText(inner.content)
      if (t === 'user') {
        return unwrapChannelWrappedText(plain).body
      }
      return plain
    }
  }
  if (t === 'system') return extractSystemMessageText(msg)
  return ''
}

/** 系统错误气泡正文：优先顶层 content，其次 api_error，再读嵌套 content 块。 */
export function extractSystemMessageText(m: unknown): string {
  const msg = m as ChatMessage | null
  if (!msg || typeof msg !== 'object' || msg.type !== 'system') return ''
  if (typeof msg.content === 'string' && msg.content.trim()) return msg.content.trim()
  if (msg.subtype === 'api_error') {
    const api = extractApiErrorText(msg)
    if (api) return api
  }
  return contentToPlainText(getMessageContentBlocks(msg)).trim()
}

/** 从 api_error 系统消息逐层解析出可读错误文案；附带重试计数与 HTTP status 前缀。 */
export function extractApiErrorText(m: unknown): string {
  const msg = m as
    | (ChatMessage & { error?: unknown; retryAttempt?: unknown; maxRetries?: unknown })
    | null
  if (!msg || msg.type !== 'system' || msg.subtype !== 'api_error') return ''
  const root = msg.error as Record<string, unknown> | null
  if (!root || typeof root !== 'object') return 'LLM API 请求失败'

  let text = ''
  const err1 = root.error as Record<string, unknown> | undefined
  const err2 = err1?.error as Record<string, unknown> | undefined
  const err3 = err2?.error as Record<string, unknown> | undefined
  const candidates = [root.message, err1?.message, err2?.message, err3?.message]
  for (let i = 0; i < candidates.length; i++) {
    const c = candidates[i]
    if (typeof c === 'string' && c.trim()) {
      text = c.trim()
      break
    }
  }
  if (!text) text = 'LLM API 请求失败'

  const jsonMatch = text.match(/\{[\s\S]*\}$/)
  if (jsonMatch) {
    try {
      const parsed = JSON.parse(jsonMatch[0])
      const inner = parsed.error || parsed
      if (inner && typeof inner.message === 'string' && inner.message.trim()) {
        const code = inner.code != null ? '（' + inner.code + '）' : ''
        text = inner.message.trim() + code
      }
    } catch {
      /* 非 JSON 后缀则保留原始 message */
    }
  }

  const attempt = Number.isFinite(msg.retryAttempt) ? (msg.retryAttempt as number) : null
  const max = Number.isFinite(msg.maxRetries) ? (msg.maxRetries as number) : null
  if (attempt != null && max != null) {
    text += ' [重试 ' + attempt + '/' + max + ']'
  }
  const status = typeof root.status === 'number' ? (root.status as number) : null
  if (status != null) {
    text = 'HTTP ' + status + ': ' + text
  }
  const guidance = llmApiErrorGuidanceText(text, status)
  if (guidance) text += '；' + guidance
  return text
}

/**
 * run 折叠头预览：把任意事件（conversation/source）提取为可展示文本，
 * 保证折叠态信息密度足够，点击后再展开完整消息列表。
 */
export function extractRunPreviewText(
  ev: TranscriptTimelineEvent,
  pairMap: ToolPairMap | null,
): string {
  if (!ev || typeof ev !== 'object') return ''
  if (ev.kind === 'source') {
    const msg = ev.payload as TranscriptSourceAgentMessage | null
    return msg && typeof msg.text === 'string' ? msg.text.trim() : ''
  }
  const toolPreview = extractToolPreviewFromEvent(ev, pairMap)
  if (toolPreview) return toolPreview
  const item = ev.payload as TranscriptRunMessage | null
  const m = (item && item.message ? item.message : null) as ChatMessage | null
  if (!m) return ''
  if (m.type === 'user' && !shouldShowWsUserMessage(m)) return ''
  if (m.type === 'user' || m.type === 'assistant') {
    const blocks = getMessageContentBlocks(m)
    const nonTool = blocks.filter(
      (b) => b && b.type !== 'tool_use' && b.type !== 'tool_result',
    )
    if (nonTool.length > 0) {
      const plain = contentToPlainText(nonTool).trim()
      if (m.type === 'user') {
        return unwrapChannelWrappedText(plain).body.trim()
      }
      return plain
    }
    return extractMessageBody(m).trim()
  }
  if (m.type === 'system') {
    if (m.subtype === 'api_error') {
      const apiText = extractApiErrorText(m)
      if (apiText) return apiText
    }
    if (typeof m.content === 'string') return m.content.trim()
    try {
      return JSON.stringify(m).slice(0, 800).trim()
    } catch {
      return ''
    }
  }
  return ''
}
