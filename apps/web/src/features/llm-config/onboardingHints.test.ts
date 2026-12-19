import { describe, expect, test } from 'bun:test'
import { copyCommandHint, probeTimeoutHint, probeStoppedHint, PROBE_REPROBE_LABEL } from './onboardingHints'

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
