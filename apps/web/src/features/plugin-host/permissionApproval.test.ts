import { describe, expect, it } from 'bun:test'
import {
  beginPermissionResponse,
  canRespondPermission,
  classifyPermissionRisk,
  formatPermissionRemaining,
  initialApprovalState,
  parsePermissionExpiresAt,
  permissionPhaseHint,
  permissionPhaseLabel,
  permissionRemainingMs,
  permissionSummaryText,
  redactPermissionSummary,
  tickPermission,
} from './permissionApproval'

/**
 * R20 / O5d：审批 UI 强化纯逻辑测试。
 * 相对时间一律注入固定 now（不使用真实时钟），避免测试夹具漂移。
 */
describe('classifyPermissionRisk', () => {
  it('grades exec as high, writers as medium, readers as low', () => {
    expect(classifyPermissionRisk('exec').level).toBe('high')
    expect(classifyPermissionRisk('Bash').level).toBe('high')
    expect(classifyPermissionRisk('exec').hint).toContain('命令')
    expect(classifyPermissionRisk('write_file').level).toBe('medium')
    expect(classifyPermissionRisk('memory_add').level).toBe('medium')
    expect(classifyPermissionRisk('memory_forget').level).toBe('medium')
    expect(classifyPermissionRisk('read_file').level).toBe('low')
    expect(classifyPermissionRisk('list_dir').level).toBe('low')
    expect(classifyPermissionRisk('read_file').label).toBe('低风险')
  })

  it('falls back to medium for unknown tools and names the tool in the hint', () => {
    const risk = classifyPermissionRisk('custom_tool')
    expect(risk.level).toBe('medium')
    expect(risk.hint).toContain('custom_tool')
  })
})

describe('redactPermissionSummary', () => {
  it('masks secret-named fields and inline secret values', () => {
    const text = redactPermissionSummary('write_file', {
      path: 'config.yaml',
      apiKey: 'sk-live-abcdef123456',
      nested: { password: 'p@ss', authorization: 'Bearer abc.def.ghi' },
    })
    expect(text).toContain('config.yaml')
    expect(text).not.toContain('sk-live-abcdef123456')
    expect(text).not.toContain('p@ss')
    expect(text).not.toContain('abc.def.ghi')
    expect(text).toContain('已脱敏')
  })

  it('masks secret patterns even under benign field names', () => {
    const text = redactPermissionSummary('exec', {
      argv: ['curl', '-H', 'Authorization: Bearer topsecret', 'url?key=sk-abcdef9876'],
    })
    expect(text).not.toContain('topsecret')
    expect(text).not.toContain('sk-abcdef9876')
    expect(text).not.toContain('enc:v1:Zm9vYmFy')
    const enc = redactPermissionSummary('x', { note: 'enc:v1:Zm9vYmFy' })
    expect(enc).not.toContain('Zm9vYmFy')
  })

  it('hides memory body text for memory tools', () => {
    const text = redactPermissionSummary('memory_add', {
      key: 'pref',
      content: '用户非常私密的记忆正文',
      text: '另一段正文',
    })
    expect(text).not.toContain('用户非常私密的记忆正文')
    expect(text).not.toContain('另一段正文')
    expect(text).toContain('记忆正文已省略')
    expect(text).toContain('pref')
  })

  it('keeps ordinary read arguments and truncates very long input', () => {
    const plain = redactPermissionSummary('read_file', { path: 'a/b.txt' })
    expect(plain).toContain('a/b.txt')
    const long = redactPermissionSummary('write_file', { content: 'x'.repeat(2000) })
    expect(long.length).toBeLessThan(900)
    expect(long).toContain('…')
    expect(redactPermissionSummary('read_file', null)).toBe('')
  })

  it('renders exec argv as a readable shell line and redacts it', () => {
    const line = permissionSummaryText('exec', {
      argv: ['echo', 'hello world', '--token', 'sk-verysecret'],
    })
    expect(line.startsWith('$ echo "hello world"')).toBe(true)
    expect(line).not.toContain('sk-verysecret')
    expect(line).toContain('已脱敏')
    const json = permissionSummaryText('read_file', { path: 'x.txt' })
    expect(json).toContain('x.txt')
  })
})

describe('relative time formatting with fixed clock', () => {
  const base = Date.parse('2026-12-23T00:00:00Z')

  it('parses RFC3339 and epoch strings', () => {
    expect(parsePermissionExpiresAt('2026-12-23T00:00:30Z')).toBe(base + 30_000)
    expect(parsePermissionExpiresAt('1797984030')).toBe(1797984030 * 1000)
    expect(parsePermissionExpiresAt('1797984030000')).toBe(1797984030000)
    expect(parsePermissionExpiresAt('not-a-date')).toBeNull()
    expect(parsePermissionExpiresAt('')).toBeNull()
    expect(parsePermissionExpiresAt(undefined)).toBeNull()
  })

  it('computes remaining milliseconds and clamps at zero', () => {
    expect(permissionRemainingMs('2026-12-23T00:00:45Z', base)).toBe(45_000)
    expect(permissionRemainingMs('2026-12-23T00:00:00Z', base)).toBe(0)
    expect(permissionRemainingMs('2026-12-22T23:59:00Z', base)).toBe(0)
    expect(permissionRemainingMs(undefined, base)).toBeNull()
  })

  it('formats Chinese countdown text', () => {
    expect(formatPermissionRemaining(45_000)).toBe('45 秒')
    expect(formatPermissionRemaining(65_000)).toBe('1 分 05 秒')
    expect(formatPermissionRemaining(1000)).toBe('1 秒')
    expect(formatPermissionRemaining(0)).toBe('已超时')
    expect(formatPermissionRemaining(-5)).toBe('已超时')
    expect(formatPermissionRemaining(null)).toBe('')
  })
})

describe('approval state machine', () => {
  const base = Date.parse('2026-12-23T00:00:00Z')
  const exp = '2026-12-23T00:00:30Z'

  it('starts waiting with remaining time', () => {
    const s = initialApprovalState('r1', exp, base)
    expect(s.phase).toBe('waiting')
    expect(s.remainingMs).toBe(30_000)
    expect(canRespondPermission(s)).toBe(true)
    expect(permissionPhaseLabel(s.phase)).toBe('等待确认')
    expect(permissionPhaseHint(s)).toContain('剩余 30 秒')
  })

  it('starts timed out when already expired', () => {
    const s = initialApprovalState('r1', '2026-12-22T23:59:00Z', base)
    expect(s.phase).toBe('timeout')
    expect(canRespondPermission(s)).toBe(false)
    expect(permissionPhaseLabel(s.phase)).toBe('已超时')
  })

  it('accepts the first response and rejects duplicates', () => {
    const s = initialApprovalState('r1', exp, base)
    const first = beginPermissionResponse(s, 'allow')
    expect(first.accepted).toBe(true)
    expect(first.state.phase).toBe('allowed')
    expect(first.state.submitting).toBe(true)
    expect(permissionPhaseLabel(first.state.phase)).toBe('已允许')
    expect(canRespondPermission(first.state)).toBe(false)
    const dup = beginPermissionResponse(first.state, 'allow')
    expect(dup.accepted).toBe(false)
    expect(dup.state).toBe(first.state)
    const swap = beginPermissionResponse(first.state, 'deny')
    expect(swap.accepted).toBe(false)
    expect(swap.state.phase).toBe('allowed')
  })

  it('keeps deny distinct from allow', () => {
    const s = initialApprovalState('r1', exp, base)
    const denied = beginPermissionResponse(s, 'deny')
    expect(denied.accepted).toBe(true)
    expect(denied.state.phase).toBe('denied')
    expect(permissionPhaseLabel(denied.state.phase)).toBe('已拒绝')
    expect(permissionPhaseHint(denied.state)).toContain('已拒绝')
  })

  it('ticks remaining time down and times out at zero', () => {
    let s = initialApprovalState('r1', exp, base)
    s = tickPermission(s, exp, base + 10_000)
    expect(s.phase).toBe('waiting')
    expect(s.remainingMs).toBe(20_000)
    const same = tickPermission(s, exp, base + 10_000)
    expect(same).toBe(s)
    s = tickPermission(s, exp, base + 30_000)
    expect(s.phase).toBe('timeout')
    expect(s.remainingMs).toBe(0)
    expect(permissionPhaseHint(s)).toContain('已超时')
    expect(beginPermissionResponse(s, 'allow').accepted).toBe(false)
  })

  it('does not change an already decided state on tick', () => {
    const s = beginPermissionResponse(initialApprovalState('r1', exp, base), 'allow').state
    expect(tickPermission(s, exp, base + 60_000)).toBe(s)
  })
})
