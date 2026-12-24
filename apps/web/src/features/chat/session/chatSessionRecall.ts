/**
 * 撤回最近一轮用户输入：目标判定、服务端请求与快照里的撤回入口标记。
 */

import { parseApiResponse } from '@/shared/api'
import { sessionApiUrl } from '@/shared/sessionApiUrl'
import { findRecallTarget } from '../ws/ChatTranscriptParse'
import type { ChatTimelineMessage, ChatTimelineSnapshot } from '../timelineTypes'

export type PendingEcho = { text: string; sourceAgent: string }
export type RecallTarget = { index: number; text: string }

/**
 * 撤回目标：尚未进入时间线的本地回显为 index -1，否则取 main run 最近一轮用户输入。
 */
export function recallTargetOf(
  pendingEcho: PendingEcho | null,
  mainMessages: Parameters<typeof findRecallTarget>[0],
): RecallTarget | null {
  if (pendingEcho) return { index: -1, text: pendingEcho.text }
  return findRecallTarget(mainMessages)
}

/** 请服务端停下该轮并撤回；成功返回，失败抛给调用方统一提示。 */
export async function requestSessionRecall(sessionId: string, index: number): Promise<void> {
  const res = await fetch(sessionApiUrl('/api/sessions/recall', sessionId), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    credentials: 'include',
    body: JSON.stringify({ index }),
  })
  await parseApiResponse(res)
}

export type RecallableOptions = {
  recalling: boolean
  attached: boolean
  hasTarget: boolean
  pendingEcho: PendingEcho | null
}

/** 在快照里给最近一条用户消息挂上撤回入口。 */
export function markRecallable(timeline: ChatTimelineSnapshot, opts: RecallableOptions): void {
  if (opts.recalling || !opts.attached || !opts.hasTarget) return
  const users = timeline.blocks
    .flatMap((block) => block.units)
    .filter((unit): unit is ChatTimelineMessage => unit.kind === 'message' && unit.type === 'user')
  const last = timeline.pendingEcho ?? users[users.length - 1]
  if (last) last.recallable = true
}
