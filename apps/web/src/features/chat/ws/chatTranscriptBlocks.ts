/**
 * transcript 消息正文的宽松形状与 content 块读取。
 * P55-B 从 `ChatTranscriptParse` 抽出：`ChatTranscriptParse`（正文/预览）与
 * `ChatTranscriptPreview`（工具摘要/配对）共用同一实现，避免出现循环依赖。
 */

/** content 块的宽松形状；仅覆盖解析用到的字段。 */
export type ContentBlock = {
  type?: string
  text?: string
  thinking?: string
  name?: string
  /** 后端下发的列表标题（reason || 入参一行） */
  title?: string
  input?: unknown
  content?: unknown
  id?: string
  tool_use_id?: string
  is_error?: boolean
  images?: Array<{ mime?: string; base64?: string }>
  /** tool_use 开始时刻（RFC3339），进行中按此前端计时 */
  startedAt?: string
  /** tool_result 完成后写入的墙钟毫秒 */
  durationMs?: number
}

/** WS 下行 message 的宽松形状。 */
export type ChatMessage = {
  type?: string
  subtype?: string
  isMeta?: boolean
  content?: unknown
  message?: { content?: unknown } | null
  error?: unknown
}

/** 从 message 取出 content 块数组；字符串 content 视为单段 text。 */
export function getMessageContentBlocks(m: unknown): ContentBlock[] {
  const msg = m as ChatMessage | null
  if (!msg || !msg.message || msg.message.content === undefined) return []
  const c = msg.message.content
  if (typeof c === 'string') return [{ type: 'text', text: c }]
  if (Array.isArray(c)) return c as ContentBlock[]
  return []
}
