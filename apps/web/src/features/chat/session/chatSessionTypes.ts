/**
 * ChatSession 的对外类型、空快照常量与信封取值小工具。
 *
 * 只被 ChatSession 及其子模块内部复用；对外导出仍从 ChatSession.ts 统一转出。
 */

import type { ChatTimelineSnapshot } from '../timelineTypes'
import type { ChatTurnStage } from '../turnStage'
import type { ContextUsage } from '../contextUsage'
import type { TurnStatus } from './chatSessionEvents'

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

export function str(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

export function rec(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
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
