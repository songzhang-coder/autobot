import { describe, expect, it } from 'bun:test'
import { anchoredScrollTop, isNearBottom, nextAutoScrollMode } from './chatSessionScroll'

function el(scrollHeight: number, scrollTop: number, clientHeight: number) {
  return { scrollHeight, scrollTop, clientHeight } as HTMLElement
}

describe('chatSessionScroll', () => {
  it('treats within-24px of the bottom as near bottom', () => {
    expect(isNearBottom(el(1000, 600, 400))).toBe(true)
    expect(isNearBottom(el(1000, 620, 400))).toBe(true)
    expect(isNearBottom(el(1000, 500, 400))).toBe(false)
    expect(isNearBottom(null)).toBe(true)
  })

  it('keeps FORCE_ON_SEND and follows sticky-bottom only near the bottom', () => {
    expect(nextAutoScrollMode('FORCE_ON_SEND', true)).toBe('FORCE_ON_SEND')
    expect(nextAutoScrollMode('STICKY_BOTTOM', true)).toBe('STICKY_BOTTOM')
    expect(nextAutoScrollMode('STICKY_BOTTOM', false)).toBe('DETACHED')
    expect(nextAutoScrollMode('DETACHED', true)).toBe('STICKY_BOTTOM')
  })

  it('restores history anchor by height delta or pins to bottom', () => {
    expect(anchoredScrollTop({ prevHeight: 1000, prevTop: 200 }, 1200)).toBe(400)
    expect(anchoredScrollTop({ prevHeight: 1000, prevTop: 0 }, 800)).toBe(0)
    expect(anchoredScrollTop({ prevHeight: 1000, prevTop: 200, pinBottom: true }, 1200)).toBe(1200)
  })
})
