import { describe, expect, it } from 'bun:test'
import { shouldShowBotList } from './hostBotListModel'

describe('hostBotListModel', () => {
  it('shows the rail only for a logged-in user once loading resolves', () => {
    expect(shouldShowBotList(true, 'user-1', false, 0)).toBe(true)
    expect(shouldShowBotList(true, 'user-1', false, 3)).toBe(true)
    expect(shouldShowBotList(true, 'user-1', true, 0)).toBe(false)
    expect(shouldShowBotList(true, 'user-1', true, 2)).toBe(true)
    expect(shouldShowBotList(false, 'user-1', false, 3)).toBe(false)
    expect(shouldShowBotList(true, '  ', false, 3)).toBe(false)
  })
})
