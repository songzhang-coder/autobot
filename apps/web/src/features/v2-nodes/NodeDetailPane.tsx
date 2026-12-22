import { useCallback, useEffect, useState } from 'react'
import { Button, EmptyState } from '@/shared/ui'
import {
  assignNodeBot,
  listNodeBots,
  renameNode,
  revokeNodeToken,
  rotateNodeToken,
  unassignNodeBot,
  type AssignedBot,
  type NodeTokenView,
  type NodeView,
} from './api'
import { NodeAuditList } from './NodeAuditList'
import { NodePromptDebug } from './NodePromptDebug'
import { TokenRevealDialog } from './TokenRevealDialog'
import {
  closeTokenReveal,
  nodeNameError,
  nodeStatusView,
  offlineReassignHint,
  openTokenReveal,
  selectOfflineCandidates,
  userFacingNodeError,
  type TokenRevealState,
} from './nodeModel'

/** 节点详情栏：改名、令牌签发/轮换/吊销、已分配 bot 与离线改派、审计与内部调试。 */
export function NodeDetailPane({
  node,
  nodes,
  onNodeUpdated,
  onRefresh,
}: {
  node: NodeView
  nodes: NodeView[]
  onNodeUpdated: (node: NodeView) => void
  onRefresh: () => void
}) {
  const [nameDraft, setNameDraft] = useState(node.name || '')
  const [nameError, setNameError] = useState('')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [bots, setBots] = useState<AssignedBot[]>([])
  const [reveal, setReveal] = useState<TokenRevealState | null>(null)
  const [reassignTo, setReassignTo] = useState('')

  useEffect(() => {
    setNameDraft(node.name || '')
    setNameError('')
  }, [node.id, node.name])

  const loadBots = useCallback(async () => {
    try {
      const items = await listNodeBots(node.nodeId)
      setBots(items)
    } catch (err) {
      setError(userFacingNodeError(err))
    }
  }, [node.nodeId])

  useEffect(() => {
    void loadBots()
  }, [loadBots])

  const status = nodeStatusView(node)
  const reassignHint = offlineReassignHint(node)
  const candidates = selectOfflineCandidates(nodes, node.nodeId)

  const submitRename = async () => {
    const local = nodeNameError(nameDraft)
    if (local) {
      setNameError(local)
      return
    }
    setNameError('')
    setBusy('rename')
    setError('')
    try {
      const updated = await renameNode(node.nodeId, nameDraft)
      onNodeUpdated(updated)
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setBusy('')
    }
  }

  const issueToken = async () => {
    setBusy('rotate')
    setError('')
    try {
      const token: NodeTokenView = await rotateNodeToken(node.nodeId, true)
      const plaintext = token.token || ''
      if (plaintext) {
        setReveal(openTokenReveal({ nodeId: node.nodeId, tokenPrefix: token.tokenPrefix }, plaintext))
      }
      onRefresh()
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setBusy('')
    }
  }

  const revokeToken = async (tokenId: string) => {
    setBusy('revoke:' + tokenId)
    setError('')
    try {
      await revokeNodeToken(node.nodeId, tokenId)
      onRefresh()
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setBusy('')
    }
  }

  const removeBot = async (botId: string) => {
    setBusy('unassign:' + botId)
    setError('')
    try {
      await unassignNodeBot(node.nodeId, botId)
      await loadBots()
      onRefresh()
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setBusy('')
    }
  }

  const reassignBot = async (botId: string) => {
    const target = reassignTo.trim()
    if (!target) {
      setError('请先选择一个在线节点作为改派目标。')
      return
    }
    setBusy('assign:' + botId)
    setError('')
    try {
      await assignNodeBot(target, botId)
      await loadBots()
      onRefresh()
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setBusy('')
    }
  }

  return (
    <section className="v2n-detail" aria-label="节点详情">
      <header className="v2n-detail-head">
        <div>
          <h3 className="v2n-detail-title">{node.name || node.nodeId}</h3>
          <span className={'v2n-badge v2n-badge-' + status.tone}>{status.label}</span>
          {status.hint ? <p className="v2n-hint">{status.hint}</p> : null}
        </div>
        <Button size="sm" onClick={onRefresh}>
          刷新
        </Button>
      </header>

      <dl className="v2n-meta">
        <div>
          <dt>节点 ID</dt>
          <dd>
            <code>{node.nodeId}</code>
          </dd>
        </div>
        <div>
          <dt>已分配 bot</dt>
          <dd>{node.assignedBotCount > 0 ? `${node.assignedBotCount} 个` : '未分配'}</dd>
        </div>
        <div>
          <dt>平台 / 版本</dt>
          <dd>
            {[node.platform, node.version].filter(Boolean).join(' / ') || '—'}
          </dd>
        </div>
        <div>
          <dt>最近心跳</dt>
          <dd>{node.lastSeenAt || '—'}</dd>
        </div>
      </dl>

      {error ? (
        <p className="v2n-error" role="alert">
          {error}
        </p>
      ) : null}

      <section className="v2n-block" aria-label="节点名称">
        <label className="v2n-field">
          <span>节点名称（1..64 字）</span>
          <input
            value={nameDraft}
            maxLength={64}
            onChange={(event) => {
              setNameDraft(event.target.value)
              setNameError('')
            }}
            aria-label="节点名称"
          />
        </label>
        {nameError ? <p className="v2n-error">{nameError}</p> : null}
        <Button size="sm" onClick={() => void submitRename()} loading={busy === 'rename'}>
          保存名称
        </Button>
      </section>

      <section className="v2n-block" aria-label="节点令牌">
        <header className="v2n-block-head">
          <h4>令牌</h4>
          <Button size="sm" variant="ink" onClick={() => void issueToken()} loading={busy === 'rotate'}>
            签发新令牌（轮换）
          </Button>
        </header>
        <p className="v2n-hint">
          明文令牌只在签发后显示一次；轮换会立即吊销该节点其余活跃令牌，请把新令牌写进本机 runtime 配置。
        </p>
        {node.tokens?.length ? (
          <ul className="v2n-token-list">
            {node.tokens.map((token) => (
              <li key={token.id} className="v2n-token-row">
                <code>{token.tokenPrefix}…</code>
                <span className="v2n-token-meta">
                  {token.revokedAt
                    ? '已吊销'
                    : token.lastUsedAt
                      ? `最近使用 ${token.lastUsedAt}`
                      : '尚未使用'}
                </span>
                {token.revokedAt ? null : (
                  <Button
                    size="sm"
                    variant="danger"
                    onClick={() => void revokeToken(token.id)}
                    loading={busy === 'revoke:' + token.id}
                  >
                    吊销
                  </Button>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="v2n-hint">该节点还没有令牌：签发一个再把 runtime 连上网关。</p>
        )}
      </section>

      <section className="v2n-block" aria-label="已分配 bot">
        <h4>已分配 bot</h4>
        {reassignHint ? <p className="v2n-hint is-warn">{reassignHint}</p> : null}
        {bots.length === 0 ? (
          <EmptyState variant="inline">
            <span>暂无 bot 归属：可在助手设置里把 bot 指派到该节点。</span>
          </EmptyState>
        ) : (
          <ul className="v2n-bot-list">
            {bots.map((bot) => (
              <li key={bot.botId} className="v2n-bot-row">
                <span className="v2n-bot-title">{bot.title || bot.botId}</span>
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => void removeBot(bot.botId)}
                  loading={busy === 'unassign:' + bot.botId}
                >
                  解除归属
                </Button>
              </li>
            ))}
          </ul>
        )}
        {!node.online && bots.length > 0 ? (
          <div className="v2n-reassign">
            <label className="v2n-field">
              <span>改派到在线节点</span>
              <select value={reassignTo} onChange={(event) => setReassignTo(event.target.value)}>
                <option value="">选择在线节点</option>
                {candidates.map((candidate) => (
                  <option key={candidate.id} value={candidate.nodeId}>
                    {candidate.name || candidate.nodeId}
                  </option>
                ))}
              </select>
            </label>
            {candidates.length === 0 ? (
              <p className="v2n-hint is-warn">
                当前没有其它在线节点；先在本机启动另一台 runtime，再回来改派。
              </p>
            ) : (
              <ul className="v2n-bot-list">
                {bots.map((bot) => (
                  <li key={bot.botId} className="v2n-bot-row">
                    <span className="v2n-bot-title">{bot.title || bot.botId}</span>
                    <Button
                      size="sm"
                      onClick={() => void reassignBot(bot.botId)}
                      loading={busy === 'assign:' + bot.botId}
                    >
                      改派
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        ) : null}
      </section>

      <NodePromptDebug nodeRef={node.nodeId} bots={bots} />

      <NodeAuditList nodeRef={node.nodeId} />

      {reveal ? (
        <TokenRevealDialog
          state={reveal}
          onClose={() => setReveal((prev) => (prev ? closeTokenReveal(prev) : null))}
        />
      ) : null}
    </section>
  )
}
