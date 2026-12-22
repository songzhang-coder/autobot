import { describe, expect, it } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { HostPermissionDialog } from './HostPermissionDialog'
import type { HostPermissionRequest } from './hostPermission'

/**
 * R20 / O5d：审批卡片渲染与可访问性（SSR 静态标记，注入固定 now）。
 * 状态机（等待/已允许/已拒绝/超时、防重复提交）在 permissionApproval.test.ts 覆盖。
 */
function req(overrides: Partial<HostPermissionRequest> = {}): HostPermissionRequest {
  return {
    requestId: 'req-1',
    sessionId: 's-1',
    toolName: 'exec',
    description: 'ask policy requires browser confirmation',
    input: { argv: ['echo', 'hello'] },
    ...overrides,
  }
}

const BASE = Date.parse('2026-12-23T00:00:00Z')
const future = '2026-12-23T00:00:45Z'
const past = '2026-12-22T23:59:00Z'
const noop = () => {}

describe('HostPermissionDialog', () => {
  it('shows tool name, risk badge and Chinese hint with accessible roles', () => {
    const html = renderToStaticMarkup(
      createElement(HostPermissionDialog, {
        perm: req({ expiresAt: future }),
        now: () => BASE,
        onAllow: noop,
        onDeny: noop,
        onTimeout: noop,
      }),
    )
    expect(html).toContain('role="dialog"')
    expect(html).toContain('aria-modal="true"')
    expect(html).toContain('aria-labelledby="')
    expect(html).toContain('aria-describedby="')
    expect(html).toContain('host-perm-toolname')
    expect(html).toContain('exec')
    expect(html).toContain('高风险')
    expect(html).toContain('风险级别：高风险')
    expect(html).toContain('可执行命令')
    expect(html).toContain('role="status"')
    expect(html).toContain('aria-live="polite"')
    expect(html).toContain('等待确认')
    expect(html).toContain('剩余 45 秒')
    expect(html).toContain('data-perm-phase="waiting"')
    // 等待中按钮可用。
    expect(html).not.toContain('disabled')
    expect(html).toContain('aria-label="参数摘要（已脱敏）"')
    expect(html).toContain('$ echo hello')
  })

  it('redacts secrets and hides memory body text in the rendered summary', () => {
    const html = renderToStaticMarkup(
      createElement(HostPermissionDialog, {
        perm: req({
          toolName: 'memory_add',
          input: { key: 'pref', content: '私密记忆正文', token: 'sk-abcdef123456' },
        }),
        now: () => BASE,
        onAllow: noop,
        onDeny: noop,
      }),
    )
    expect(html).not.toContain('私密记忆正文')
    expect(html).not.toContain('sk-abcdef123456')
    expect(html).toContain('记忆正文已省略')
    expect(html).toContain('已脱敏')
    expect(html).toContain('中风险')
    expect(html).toContain('pref')
  })

  it('renders timeout state as disabled with expired hint', () => {
    const html = renderToStaticMarkup(
      createElement(HostPermissionDialog, {
        perm: req({ expiresAt: past }),
        now: () => BASE,
        onAllow: noop,
        onDeny: noop,
        onTimeout: noop,
      }),
    )
    expect(html).toContain('data-perm-phase="timeout"')
    expect(html).toContain('已超时')
    expect(html).toContain('disabled')
    expect(html).toContain('aria-disabled="true"')
    expect(html).not.toContain('等待确认')
  })

  it('omits countdown when expiresAt is missing and stays waiting', () => {
    const html = renderToStaticMarkup(
      createElement(HostPermissionDialog, {
        perm: req({ toolName: 'read_file', input: { path: 'README.md' } }),
        now: () => BASE,
        onAllow: noop,
        onDeny: noop,
      }),
    )
    expect(html).toContain('低风险')
    expect(html).toContain('等待确认')
    expect(html).not.toContain('剩余')
    expect(html).toContain('README.md')
    expect(html).not.toContain('disabled')
  })
})
