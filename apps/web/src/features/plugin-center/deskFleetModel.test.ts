import { describe, expect, it } from 'bun:test'
import { deskNodeStatusLabel } from './deskFleetModel'

describe('deskFleetModel deskNodeStatusLabel', () => {
  it('maps desk node statuses to Chinese labels', () => {
    expect(deskNodeStatusLabel('ready')).toBe('就绪')
    expect(deskNodeStatusLabel('draining')).toBe('排水迁移中')
    expect(deskNodeStatusLabel('offline')).toBe('离线')
    expect(deskNodeStatusLabel('retired')).toBe('已退役')
  })

  it('keeps unknown statuses visible and explains empty status', () => {
    expect(deskNodeStatusLabel('booting')).toBe('booting')
    expect(deskNodeStatusLabel('')).toBe('未知状态')
  })
})
