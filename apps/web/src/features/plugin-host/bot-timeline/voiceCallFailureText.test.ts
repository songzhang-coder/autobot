import { describe, expect, it } from 'bun:test'
import { voiceCallFailureText } from './voiceCallFailureText'

describe('voiceCallFailureText', () => {
  it('explains microphone permission and missing device failures', () => {
    const denied = voiceCallFailureText(new Error('NotAllowedError: Permission denied'))
    expect(denied).toContain('麦克风权限')
    expect(denied).toContain('允许')
    const missing = voiceCallFailureText('NotFoundError: Requested device not found')
    expect(missing).toContain('麦克风')
    expect(missing).toContain('设备')
    expect(voiceCallFailureText('NotReadableError: Could not start audio source')).toContain('占用')
  })

  it('explains insecure context, connection and service failures', () => {
    expect(voiceCallFailureText('Cannot read properties of undefined (reading getUserMedia)')).toContain('HTTPS')
    expect(voiceCallFailureText('媒体设备不可用')).toContain('HTTPS')
    expect(voiceCallFailureText('语音连接失败')).toContain('连接')
    expect(voiceCallFailureText('语音上游未配置')).toContain('语音服务')
    expect(voiceCallFailureText('502 bad gateway')).toContain('语音服务')
  })

  it('keeps a fallback with the raw detail and a next step', () => {
    expect(voiceCallFailureText('')).toContain('未知错误')
    const raw = voiceCallFailureText(new Error('boom detail'))
    expect(raw).toContain('通话失败')
    expect(raw).toContain('boom detail')
    expect(raw).toContain('重试')
  })
})
