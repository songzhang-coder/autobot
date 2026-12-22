import { afterEach, describe, expect, it } from 'bun:test'
import {
  auditDetailText,
  auditEventLabel,
  auditNextBeforeId,
  closeTokenReveal,
  generateNodeId,
  isNodesSettingsPath,
  markTokenCopied,
  nodeAuditQuery,
  nodeNameError,
  nodeStatusView,
  offlineReassignHint,
  openTokenReveal,
  revealTokenText,
  selectOfflineCandidates,
  userFacingNodeError,
} from './nodeModel'

const g = globalThis as { window?: unknown; localStorage?: unknown }
const realWindow = g.window
const realLocalStorage = g.localStorage

afterEach(() => {
  g.window = realWindow
  g.localStorage = realLocalStorage
})

describe('nodeModel', () => {
  it('only treats /settings/nodes as the nodes settings deep link', () => {
    expect(isNodesSettingsPath('/settings/nodes')).toBe(true)
    expect(isNodesSettingsPath('/settings/nodes/')).toBe(true)
    expect(isNodesSettingsPath('/settings/models')).toBe(false)
    expect(isNodesSettingsPath('/settings/nodes/abc')).toBe(false)
    expect(isNodesSettingsPath('')).toBe(false)
  })

  it('builds audit query strings with optional filters only', () => {
    expect(nodeAuditQuery({ limit: 20 })).toBe('limit=20')
    expect(nodeAuditQuery({ limit: 20, beforeId: 7 })).toBe('limit=20&beforeId=7')
    expect(nodeAuditQuery({ limit: 200, eventType: 'turn.event' })).toBe('limit=200&eventType=turn.event')
    expect(nodeAuditQuery({ limit: 20, eventType: '   ' })).toBe('limit=20')
  })

  it('normalizes audit paging cursors', () => {
    expect(auditNextBeforeId({ items: [], nextBeforeId: 0 })).toBe(0)
    expect(auditNextBeforeId({ items: [{ id: 5 }], nextBeforeId: 5 })).toBe(5)
    expect(auditNextBeforeId({ items: [{ id: 5 }], nextBeforeId: -3 })).toBe(0)
    expect(auditNextBeforeId(null)).toBe(0)
  })

  it('labels known audit event types and keeps unknown ones readable', () => {
    expect(auditEventLabel('provider.push')).toBe('模型配置下发')
    expect(auditEventLabel('turn.event')).toBe('回话事件')
    expect(auditEventLabel('turn.prompt')).toBe('调试提示')
    expect(auditEventLabel('node.hello')).toBe('节点上线')
    expect(auditEventLabel('token.rotate')).toBe('令牌轮换')
    expect(auditEventLabel('custom.thing')).toBe('custom.thing')
  })

  it('renders audit details as sanitized one-line JSON', () => {
    expect(auditDetailText({ providerId: 'p1', apiKey: '***' })).toBe('{"apiKey":"***","providerId":"p1"}')
    expect(auditDetailText({})).toBe('{}')
    expect(auditDetailText(null)).toBe('')
    const long = auditDetailText({ blob: 'x'.repeat(400) })
    expect(long.length).toBeLessThanOrEqual(260)
    expect(long).toEndWith('…')
    // 详情里若出现敏感键值也不额外打印明文：后端已脱敏，这里只做展示截断。
    expect(auditDetailText({ token: '***' })).toBe('{"token":"***"}')
  })

  it('describes online / offline / stale nodes with a next step', () => {
    const online = nodeStatusView({ online: true, status: 'online' })
    expect(online.label).toBe('在线')
    expect(online.tone).toBe('ok')

    const offline = nodeStatusView({ online: false, status: 'offline' })
    expect(offline.label).toBe('离线')
    expect(offline.hint).toContain('安装命令')

    const stale = nodeStatusView({ online: false, status: 'online' })
    expect(stale.label).toBe('离线')
    expect(stale.hint).toContain('重连')
  })

  it('validates node names locally (1..64 characters after trim)', () => {
    expect(nodeNameError('节点甲')).toBe('')
    expect(nodeNameError('  节点甲  ')).toBe('')
    expect(nodeNameError('')).toContain('1..64')
    expect(nodeNameError('   ')).toContain('1..64')
    expect(nodeNameError('a'.repeat(64))).toBe('')
    expect(nodeNameError('a'.repeat(65))).toContain('1..64')
  })

  it('suggests reassigning bots when a node is offline', () => {
    const hint = offlineReassignHint({ online: false, assignedBotCount: 2 })
    expect(hint).toContain('离线')
    expect(hint).toContain('改派')
    expect(offlineReassignHint({ online: true, assignedBotCount: 2 })).toBe('')
    expect(offlineReassignHint({ online: false, assignedBotCount: 0 })).toBe('')
  })

  it('only offers online nodes as reassignment targets', () => {
    const nodes = [
      { nodeId: 'rt-a', name: '在线甲', online: true, assignedBotCount: 1 },
      { nodeId: 'rt-b', name: '离线乙', online: false, assignedBotCount: 0 },
      { nodeId: 'rt-c', name: '在线丙', online: true, assignedBotCount: 3 },
    ]
    const targets = selectOfflineCandidates(nodes, 'rt-a')
    expect(targets.map((n) => n.nodeId)).toEqual(['rt-c'])
    expect(selectOfflineCandidates(nodes, '')).toHaveLength(2)
  })

  it('keeps the plaintext token only in memory and drops it on close', () => {
    const stored: string[] = []
    g.localStorage = {
      setItem: (k: string, v: string) => stored.push(k + '=' + v),
      removeItem: () => undefined,
      getItem: () => null,
    }
    const open = openTokenReveal({ nodeId: 'rt-a', tokenPrefix: 'nt_abcd12' }, 'nt_fake_plaintext_once')
    expect(open.plaintext).toBe('nt_fake_plaintext_once')
    expect(revealTokenText(open)).toContain('只显示这一次')
    expect(revealTokenText(open)).toContain('nt_fake_plaintext_once')

    const copied = markTokenCopied(open)
    expect(copied.copied).toBe(true)
    expect(copied.plaintext).toBe('nt_fake_plaintext_once')

    expect(closeTokenReveal(copied).plaintext).toBe('')
    expect(closeTokenReveal(open).plaintext).toBe('')
    // 明文绝不落本地存储。
    expect(stored).toHaveLength(0)
  })

  it('generates gateway-compatible node ids (rt- + 16 lowercase hex)', () => {
    for (let i = 0; i < 8; i += 1) {
      expect(generateNodeId()).toMatch(/^rt-[0-9a-f]{16}$/)
    }
    const ids = new Set([generateNodeId(), generateNodeId(), generateNodeId()])
    expect(ids.size).toBe(3)
  })

  it('maps network failures to an actionable gateway hint and keeps server text', () => {
    expect(userFacingNodeError(new Error('Failed to fetch'))).toContain('无法连接网关')
    expect(userFacingNodeError(new Error('节点不存在，或不属于当前登录账号'))) .toBe(
      '节点不存在，或不属于当前登录账号',
    )
    expect(userFacingNodeError(null)).toBe('操作失败，请稍后重试。')
  })

  it('never echoes the plaintext token into audit/log friendly text', () => {
    const open = openTokenReveal({ nodeId: 'rt-a', tokenPrefix: 'nt_abcd12' }, 'nt_fake_plaintext_once')
    const copy = markTokenCopied(open)
    expect(revealTokenText(copy)).toContain('已复制')
    expect(revealTokenText({ ...copy, plaintext: '' })).toBe('令牌窗口已关闭；需要新令牌请重新生成。')
  })
})
