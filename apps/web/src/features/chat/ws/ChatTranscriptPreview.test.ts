import { describe, expect, test } from 'bun:test'
import { buildToolPairMap, extractToolPreviewFromEvent, toolInputSummary } from './ChatTranscriptPreview'

function row(message: unknown) {
  return { message } as never
}

function ev(message: unknown) {
  return { kind: 'conversation', payload: { message } } as never
}

describe('toolInputSummary', () => {
  test('prefers reason, then command, and truncates to one line', () => {
    expect(toolInputSummary({ reason: '  check   logs ', command: 'ls' })).toBe('check logs')
    expect(toolInputSummary({ command: 'echo hi' })).toBe('echo hi')
    const long = 'x'.repeat(200)
    const cut = toolInputSummary({ command: long })
    expect(cut.endsWith('…')).toBe(true)
    expect(cut.length).toBe(81)
    expect(toolInputSummary(null)).toBe('')
  })

  test('joins known fields and arrays, falls back to JSON', () => {
    const joined = toolInputSummary({ action: 'click', nodeId: 'n1' })
    expect(joined).toContain('click')
    expect(joined).toContain('n1')
    expect(toolInputSummary({ args: ['a', 'b'] })).toBe('a b')
    expect(toolInputSummary({ unknownField: 1 })).toBe('{"unknownField":1}')
  })
})

describe('buildToolPairMap', () => {
  test('pairs tool_use and tool_result by id', () => {
    const items = [
      ev({
        type: 'assistant',
        message: {
          content: [{ type: 'tool_use', id: 't1', name: 'Bash', input: { command: 'ls' } }],
        },
      }),
      ev({ type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 't1', content: 'ok' }] } }),
    ]
    const map = buildToolPairMap(items)
    expect(map.size).toBe(1)
    expect(map.get('t1')?.callBlock?.name).toBe('Bash')
    expect(map.get('t1')?.resultBlock?.content).toBe('ok')
    expect(map.get('t1')?.callEv).not.toBeNull()
  })

  test('accepts raw run rows and ignores source events', () => {
    const map = buildToolPairMap([
      { kind: 'source' },
      row({ type: 'assistant', message: { content: [{ type: 'tool_use', id: 't2', name: 'Read' }] } }),
    ])
    expect(map.size).toBe(1)
    expect(map.get('t2')?.callEv).toBeNull()
    expect(buildToolPairMap('nope').size).toBe(0)
  })
})

describe('extractToolPreviewFromEvent', () => {
  test('shows tool name plus call summary for results', () => {
    const items = [
      ev({
        type: 'assistant',
        message: { content: [{ type: 'tool_use', id: 't3', name: 'Bash', input: { command: 'go test' } }] },
      }),
    ]
    const map = buildToolPairMap(items)
    expect(extractToolPreviewFromEvent(items[0] as never, map)).toBe('Bash · go test')
    const resultEvent = ev({
      type: 'user',
      message: { content: [{ type: 'tool_result', tool_use_id: 't3', content: 'ok' }] },
    })
    expect(extractToolPreviewFromEvent(resultEvent as never, map)).toBe('Bash · go test')
    const plain = ev({ type: 'assistant', message: { content: [{ type: 'text', text: 'hi' }] } })
    expect(extractToolPreviewFromEvent(plain as never, map)).toBe('')
  })
})
