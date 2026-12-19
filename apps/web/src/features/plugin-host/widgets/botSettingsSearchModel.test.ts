import { describe, expect, it } from 'bun:test'
import {
  isBotSettingsEditableTarget,
  nextBotSettingsSearchQuery,
} from './botSettingsSearchModel'

describe('botSettingsSearchModel', () => {
  it('appends printable keys and handles backspace and escape', () => {
    expect(nextBotSettingsSearchQuery('', 'a')).toBe('a')
    expect(nextBotSettingsSearchQuery('ab', 'c')).toBe('abc')
    expect(nextBotSettingsSearchQuery('ab', 'Backspace')).toBe('a')
    expect(nextBotSettingsSearchQuery('', 'Backspace')).toBeNull()
    expect(nextBotSettingsSearchQuery('ab', 'Escape')).toBe('')
    expect(nextBotSettingsSearchQuery('', 'Escape')).toBeNull()
  })

  it('ignores non-printable keys and modifier chords', () => {
    expect(nextBotSettingsSearchQuery('ab', 'Enter')).toBeNull()
    expect(nextBotSettingsSearchQuery('ab', 'Shift')).toBeNull()
  })

  it('treats form controls and contenteditable elements as editable targets', () => {
    expect(isBotSettingsEditableTarget({ tagName: 'INPUT' })).toBe(true)
    expect(isBotSettingsEditableTarget({ tagName: 'textarea' })).toBe(true)
    expect(isBotSettingsEditableTarget({ tagName: 'SELECT' })).toBe(true)
    expect(isBotSettingsEditableTarget({ tagName: 'DIV', isContentEditable: true })).toBe(true)
    expect(isBotSettingsEditableTarget({ tagName: 'DIV' })).toBe(false)
    expect(isBotSettingsEditableTarget(null)).toBe(false)
  })
})
