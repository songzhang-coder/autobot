import { describe, expect, test } from 'bun:test'
import {
  buildMainTimelineBlocks,
  compareTranscriptTimelineEvents,
  groupMainTimelineBlocks,
  resolveTranscriptDisplayAgent,
  type TranscriptTimelineEvent,
} from './ChatTranscriptTimeline'

describe('ChatTranscriptTimeline', () => {
  test('resolves display agent and compares events', () => {
    expect(resolveTranscriptDisplayAgent('run-1', ' Reviewer ', 'main-agent')).toBe('Reviewer')
    expect(resolveTranscriptDisplayAgent('main', '', 'main-agent')).toBe('main-agent')
    expect(resolveTranscriptDisplayAgent('run-x', '', 'main-agent')).toBe('unknown-agent')
    const a = { ts: '2026-01-01T00:00:01Z', arrivalSeq: 2, fallbackOrder: 0 } as TranscriptTimelineEvent
    const b = { ts: '2026-01-01T00:00:02Z', arrivalSeq: 1, fallbackOrder: 0 } as TranscriptTimelineEvent
    expect(compareTranscriptTimelineEvents(a, b)).toBeLessThan(0)
    const c = { ts: '', arrivalSeq: 1, fallbackOrder: 1 } as TranscriptTimelineEvent
    const d = { ts: '', arrivalSeq: 2, fallbackOrder: 0 } as TranscriptTimelineEvent
    expect(compareTranscriptTimelineEvents(c, d)).toBeLessThan(0)
    const e = { ts: '', arrivalSeq: 1, fallbackOrder: 2 } as TranscriptTimelineEvent
    expect(compareTranscriptTimelineEvents(c, e)).toBeLessThan(0)
  })

  test('groups main events into one segment', () => {
    const first = { sourceAgent: 'agent-a', kind: 'conversation' } as TranscriptTimelineEvent
    const second = { sourceAgent: 'agent-b', kind: 'source' } as TranscriptTimelineEvent
    const blocks = groupMainTimelineBlocks([first, second])
    expect(blocks.length).toBe(1)
    expect(blocks[0].segmentSeq).toBe(1)
    expect(blocks[0].isMainSegment).toBe(true)
    expect(blocks[0].sourceAgent).toBe('agent-a')
    expect(blocks[0].items.length).toBe(2)
    expect(groupMainTimelineBlocks([]).length).toBe(0)
  })

  test('builds main timeline blocks from buffers, stream and source messages', () => {
    const mainMsg = {
      message: { type: 'assistant' },
      sourceAgent: 'agent-a',
      scheduledTrigger: false,
      ts: '2026-01-01T00:00:01Z',
      arrivalSeq: 1,
    }
    const blocks = buildMainTimelineBlocks({
      messagesByRun: new Map([
        ['main', [mainMsg]],
        ['run-2', [{ ...mainMsg, ts: '2026-01-01T00:00:09Z' }]],
      ]),
      streamByRun: new Map([['main', { index: 2, text: 'streaming' }]]),
      sourceAgentMessages: [{
        key: 'k1',
        source: 'system',
        runId: 'main',
        correlationId: '',
        text: 'failed',
        status: 'failed',
        scheduledTrigger: false,
        ts: '2026-01-01T00:00:02Z',
        arrivalSeq: 7,
      }],
      currentAgent: 'agent-main',
    })
    expect(blocks.length).toBe(1)
    expect(blocks[0].items.length).toBe(3)
    expect(blocks[0].items.map((it) => it.kind)).toEqual(['conversation', 'source', 'conversation'])
    expect(blocks[0].items[2].bufferIndex).toBe(2)
  })
})
