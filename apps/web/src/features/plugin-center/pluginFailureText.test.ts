import { describe, expect, it } from 'bun:test'
import { mergeRequestFailureText, settingsLoadFailureText } from './pluginFailureText'

describe('pluginFailureText', () => {
  it('turns common merge-request failures into actionable Chinese', () => {
    expect(mergeRequestFailureText(new Error('not a git repository'))).toContain('不是 Git 仓库')
    expect(mergeRequestFailureText(new Error('No configured push destination'))).toContain('未配置可推送的远端')
    expect(mergeRequestFailureText(new Error('Authentication failed for https://gitlab.example/repo'))).toContain('推送鉴权失败')
    expect(mergeRequestFailureText(new Error('! [rejected] main -> main (non-fast-forward)'))).toContain('远端已有新提交')
    expect(mergeRequestFailureText(new Error('boom'))).toContain('请检查网络')
  })

  it('explains settings load failures and points at the retry action', () => {
    expect(settingsLoadFailureText(new Error('HTTP 500'))).toContain('插件设置加载失败')
    expect(settingsLoadFailureText(new Error('HTTP 500'))).toContain('重试加载')
    expect(settingsLoadFailureText('')).toContain('未知错误')
  })
})
