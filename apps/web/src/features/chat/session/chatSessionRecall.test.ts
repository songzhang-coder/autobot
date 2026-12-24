import { describe, expect, it } from 'bun:test'
import type { ChatTimelineMessage, ChatTimelineSnapshot, ChatTimelineUnit } from '../timelineTypes'
import { markRecallable, recallTargetOf } from './chatSessionRecall'

function userMsg(text: string): ChatTimelineMessage {
  return {
    kind: 'message',
    type: 'user',
    label: 'User',
    text,
    html: '',
    renderAsMarkdown: false,
    scheduled: false,
    pending: false,
    channelInbound: false,
  }
}

function envelopeUser(text: string, extra: Record<string, unknown> = {}) {
  return {
    message: {
      type: 'user',
      ...extra,
      message: { role: 'user', content: [{ type: 'text', text }] },
    },
  }
}

const envelopeAssistant = {
  message: { type: 'assistant', message: { role: 'assistant', content: 'ok' } },
}

function timelineOf(
  units: ChatTimelineUnit[],
  pendingEcho: ChatTimelineMessage | null = null,
): ChatTimelineSnapshot {
  return {
    mode: 'content',
    blocks: [
      { key: 'main', runId: 'main', summary: '', preview: '', main: true, scheduled: false, units },
    ],
    pendingEcho,
    streams: [],
    scrollToBottom: false,
    revision: 3,
  }
}

describe('chatSessionRecall', () => {
  it('recallTargetOf prefers pending echo with index -1', () => {
    expect(recallTargetOf({ text: '本地回显', sourceAgent: 'u1' }, [envelopeUser('旧消息')])).toEqual({
      index: -1,
      text: '本地回显',
    })
  })

  it('recallTargetOf falls back to the latest user prompt in main run', () => {
    const messages = [envelopeUser('a'), envelopeAssistant, envelopeUser('b'), envelopeAssistant]
    expect(recallTargetOf(null, messages)).toEqual({ index: 2, text: 'b' })
    expect(recallTargetOf(null, [])).toBeNull()
  })

  it('markRecallable marks only the latest user message', () => {
    const timeline = timelineOf([userMsg('a'), userMsg('b')])
    markRecallable(timeline, { recalling: false, attached: true, hasTarget: true, pendingEcho: null })
    const units = timeline.blocks[0].units as ChatTimelineMessage[]
    expect(units.map((u) => u.recallable === true)).toEqual([false, true])
  })

  it('markRecallable prefers pending echo over last user bubble', () => {
    const pending = userMsg('本地回显')
    const timeline = timelineOf([userMsg('a'), userMsg('b')], pending)
    markRecallable(timeline, { recalling: false, attached: true, hasTarget: true, pendingEcho: { text: '本地回显', sourceAgent: 'u1' } })
    const units = timeline.blocks[0].units as ChatTimelineMessage[]
    expect(units.map((u) => u.recallable === true)).toEqual([false, false])
    expect(timeline.pendingEcho?.recallable).toBe(true)
  })

  it('markRecallable is a no-op while recalling, detached, or without target', () => {
    for (const opts of [
      { recalling: true, attached: true, hasTarget: true, pendingEcho: null },
      { recalling: false, attached: false, hasTarget: true, pendingEcho: null },
      { recalling: false, attached: true, hasTarget: false, pendingEcho: null },
    ]) {
      const timeline = timelineOf([userMsg('a')])
      markRecallable(timeline, opts)
      const units = timeline.blocks[0].units as ChatTimelineMessage[]
      expect(units.map((u) => u.recallable === true)).toEqual([false])
    }
  })
})
