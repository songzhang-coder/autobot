import { describe, expect, it } from 'bun:test'
import type { ChatTimelineSnapshot, ChatTimelineUnit } from '../timelineTypes'
import { timelineFromDisplayUnits } from './chatSessionTimelineModel'

const base: ChatTimelineSnapshot = {
  mode: 'loading',
  blocks: [],
  pendingEcho: null,
  streams: [],
  scrollToBottom: false,
  revision: 7,
}

describe('chatSessionTimelineModel', () => {
  it('pours backend units into the main block and keeps pending echo', () => {
    const units = [{ kind: 'message', type: 'assistant', text: 'x' }] as ChatTimelineUnit[]
    const out = timelineFromDisplayUnits(base, units, true)
    expect(out.mode).toBe('content')
    expect(out.blocks.length).toBe(1)
    expect(out.blocks[0].main).toBe(true)
    expect(out.blocks[0].units).toBe(units)
    expect(out.revision).toBe(7)
  })

  it('stays loading before attach and placeholder for an empty attached session', () => {
    expect(timelineFromDisplayUnits(base, [], false).mode).toBe('loading')
    expect(timelineFromDisplayUnits(base, [], true).mode).toBe('placeholder')
  })
})
