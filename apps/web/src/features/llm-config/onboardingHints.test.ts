import { describe, expect, test } from 'bun:test'
import {
  copyCommandHint,
  modelStatusStepText,
  probeTimeoutHint,
  probeStoppedHint,
  PROBE_REPROBE_LABEL,
} from './onboardingHints'

describe('onboarding probe hints', () => {
  test('timeout hint lists ordered checks and keeps the re-probe action', () => {
    const text = probeTimeoutHint()
    expect(text).toContain('安装命令')
    expect(text).toContain('网关地址')
    expect(text).toContain('重新检测')
    for (const step of ['1)', '2)', '3)']) {
      expect(text).toContain(step)
    }
  })

  test('timeout and stopped hints are distinct and never blame the user silently', () => {
    expect(probeTimeoutHint()).not.toBe(probeStoppedHint())
    expect(probeStoppedHint()).toContain('重新检测')
    expect(probeStoppedHint()).toContain('停止检测')
    expect(PROBE_REPROBE_LABEL).toBe('重新检测')
  })
})

describe('install command copy feedback', () => {
  test('success hint names the copied platform', () => {
    expect(copyCommandHint('Linux', true)).toBe('已复制 Linux 安装命令')
  })

  test('failure hint explains the manual fallback and the secure-context requirement', () => {
    const text = copyCommandHint('Windows', false)
    expect(text).toContain('复制失败')
    expect(text).toContain('手动选中')
    expect(text).toContain('HTTPS')
  })
})

// P43-A：引导卡第 1 步读取 /api/llm/status 失败时原先被静默吞掉，
// 页面会永远停在「正在读取模型状态…」；需要明确提示网关不可达并可重试。
describe('onboarding model status step', () => {
  test('shows loading only before the first read finishes', () => {
    const res = modelStatusStepText(null, false)
    expect(res.text).toBe('正在读取模型状态…')
    expect(res.canRetry).toBe(false)
  })

  test('read failure without status explains gateway reachability and offers retry', () => {
    const res = modelStatusStepText(null, true)
    expect(res.text).toContain('无法读取模型状态')
    expect(res.text).toContain('网关')
    expect(res.canRetry).toBe(true)
  })

  test('configured status keeps source wording and never shows retry', () => {
    expect(modelStatusStepText({ configured: true, source: 'db' }, false)).toEqual({
      text: '已配置（设置页），可跳过',
      canRetry: false,
    })
    expect(modelStatusStepText({ configured: true, source: 'env' }, true)).toEqual({
      text: '已配置（环境变量），可跳过',
      canRetry: false,
    })
  })

  test('missing default model is called out even if a later refresh fails', () => {
    expect(modelStatusStepText({ configured: false, source: 'none' }, true)).toEqual({
      text: '尚未配置默认模型',
      canRetry: false,
    })
  })
})
