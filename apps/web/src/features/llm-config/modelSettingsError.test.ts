import { describe, expect, it } from 'bun:test'
import { modelSettingsErrorMessage } from './modelSettings'

describe('modelSettingsErrorMessage', () => {
  it('network failures explain how to reach the gateway instead of showing Failed to fetch', () => {
    for (const raw of ['Failed to fetch', 'Load failed', 'NetworkError when attempting to fetch resource.', 'fetch failed']) {
      const msg = modelSettingsErrorMessage(new TypeError(raw))
      expect(msg).toContain('无法连接网关')
      expect(msg).toContain('网络可达')
      expect(msg).not.toContain('Failed to fetch')
    }
  })

  it('expired login asks the user to refresh and sign in again', () => {
    for (const raw of ['未登录', 'HTTP 401 unauthorized']) {
      const msg = modelSettingsErrorMessage(new Error(raw))
      expect(msg).toContain('登录状态已失效')
      expect(msg).toContain('重新登录')
    }
  })

  it('keeps readable server-side messages as-is', () => {
    expect(modelSettingsErrorMessage(new Error('默认服务商不能直接删除'))).toBe('默认服务商不能直接删除')
    expect(modelSettingsErrorMessage(new Error('请填写模型名'))).toBe('请填写模型名')
  })

  it('never stays blank on unknown or empty errors', () => {
    expect(modelSettingsErrorMessage(undefined)).toBe('请求失败，请稍后重试')
    expect(modelSettingsErrorMessage(new Error('   '))).toBe('请求失败，请稍后重试')
    expect(modelSettingsErrorMessage('')).toBe('请求失败，请稍后重试')
  })
})
