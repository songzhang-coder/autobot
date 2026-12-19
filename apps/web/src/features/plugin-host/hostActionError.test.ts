import { describe, expect, it } from 'bun:test'
import { hostActionError } from './hostActionError'

/**
 * P45-A：宿主面板里的上传/删除唤醒/删除周期失败提示。
 * 这些路径过去直接把 `error.message` 拼在中文后面，断网时会显示
 * `上传失败: TypeError: Failed to fetch`；统一走 hostActionError 给出可操作中文。
 */
describe('hostActionError', () => {
  it('turns network failures into actionable Chinese guidance', () => {
    const text = hostActionError('上传失败', new TypeError('Failed to fetch'))
    expect(text).toBe('上传失败：无法连接网关：请确认网关进程在运行、网络可达，然后重试。')
    expect(text).not.toContain('Failed to fetch')
    expect(text).not.toContain('TypeError')
  })

  it('keeps a localized server message after the action label', () => {
    expect(hostActionError('删除唤醒失败', new Error('助手不存在，请刷新后重试。'))).toBe(
      '删除唤醒失败：助手不存在，请刷新后重试。',
    )
  })

  it('handles non-Error thrown values', () => {
    expect(hostActionError('删除周期失败', 'boom')).toBe('删除周期失败：boom')
  })

  it('falls back to a retry hint and default label', () => {
    expect(hostActionError('', undefined)).toBe('操作失败：操作失败，请稍后重试。')
    expect(hostActionError('   ', new Error('Load failed'))).toBe(
      '操作失败：无法连接网关：请确认网关进程在运行、网络可达，然后重试。',
    )
  })
})
