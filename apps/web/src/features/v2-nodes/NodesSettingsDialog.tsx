import { useCallback, useEffect, useState } from 'react'
import { Button, EmptyState, LoadingState, Modal } from '@/shared/ui'
import {
  createNode,
  getNode,
  listNodes,
  type NodeTokenView,
  type NodeView,
} from './api'
import { NodeDetailPane } from './NodeDetailPane'
import { NodeListPanel } from './NodeListPanel'
import { TokenRevealDialog } from './TokenRevealDialog'
import {
  closeTokenReveal,
  generateNodeId,
  openTokenReveal,
  userFacingNodeError,
  type TokenRevealState,
} from './nodeModel'
import './v2-nodes.css'

/** Web 节点管理页（/settings/nodes）：列表 + 详情 + 一次性令牌弹层。 */
export function NodesSettingsDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [nodes, setNodes] = useState<NodeView[]>([])
  const [selectedId, setSelectedId] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [createName, setCreateName] = useState('')
  const [creating, setCreating] = useState(false)
  const [reveal, setReveal] = useState<TokenRevealState | null>(null)

  const load = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const items = await listNodes()
      setNodes(items)
      setSelectedId((prev) => {
        if (prev && items.some((item) => item.id === prev)) return prev
        return items[0]?.id || ''
      })
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!open) return
    void load()
  }, [open, load])

  const selected = nodes.find((node) => node.id === selectedId) || nodes[0]

  const refreshSelected = async () => {
    await load()
    if (!selected) return
    try {
      const fresh = await getNode(selected.nodeId)
      setNodes((prev) => prev.map((item) => (item.id === fresh.id ? fresh : item)))
    } catch (err) {
      setError(userFacingNodeError(err))
    }
  }

  const submitCreate = async () => {
    const name = createName.trim()
    if (!name) {
      setError('请先填写节点名称（例如「我的 MacBook」）。')
      return
    }
    setCreating(true)
    setError('')
    try {
      const result = await createNode({ nodeId: generateNodeId(), name })
      const token: NodeTokenView | undefined = result.token
      if (token?.token) {
        setReveal(
          openTokenReveal({ nodeId: result.node.nodeId, tokenPrefix: token.tokenPrefix }, token.token),
        )
      }
      setCreateName('')
      await load()
      setSelectedId(result.node.id)
    } catch (err) {
      setError(userFacingNodeError(err))
    } finally {
      setCreating(false)
    }
  }

  return (
    <Modal
      open={open}
      title="Runtime 节点"
      meta="管理连接本网关的 runtime 节点：令牌、bot 归属、审计与内部调试。"
      size="xl"
      onClose={onClose}
      bodyClassName="v2n-body"
    >
      <div className="v2n-page">
        <aside className="v2n-side">
          <section className="v2n-create" aria-label="创建节点">
            <label className="v2n-field">
              <span>新节点名称</span>
              <input
                value={createName}
                maxLength={64}
                placeholder="例如 我的 MacBook"
                onChange={(event) => setCreateName(event.target.value)}
                aria-label="新节点名称"
              />
            </label>
            <Button size="sm" variant="primary" onClick={() => void submitCreate()} loading={creating}>
              创建节点并签发令牌
            </Button>
            <p className="v2n-hint">创建后会把明文令牌显示一次，再在本机把令牌写进 runtime 配置。</p>
          </section>
          {error ? (
            <p className="v2n-error" role="alert">
              {error}
            </p>
          ) : null}
          {loading && nodes.length === 0 ? (
            <LoadingState className="v2n-loading" label="正在加载节点…">
              正在加载节点…
            </LoadingState>
          ) : nodes.length === 0 && !loading ? (
            <EmptyState variant="panel">
              <strong>还没有节点</strong>
              <span>先创建节点拿到令牌，再在本机执行安装命令把 runtime 连上网关。</span>
            </EmptyState>
          ) : (
            <NodeListPanel
              nodes={nodes}
              selectedId={selected?.id || ''}
              loading={loading}
              error={error}
              onSelect={(node) => setSelectedId(node.id)}
            />
          )}
        </aside>
        <div className="v2n-main">
          {selected ? (
            <NodeDetailPane
              node={selected}
              nodes={nodes}
              onNodeUpdated={(updated) => {
                setNodes((prev) => prev.map((item) => (item.id === updated.id ? updated : item)))
              }}
              onRefresh={() => void refreshSelected()}
            />
          ) : (
            <EmptyState variant="panel">
              <strong>选择或创建一个节点</strong>
              <span>节点连上网关后，可以在这里签发令牌、改派 bot、查看审计与下发调试 prompt。</span>
            </EmptyState>
          )}
        </div>
      </div>
      {reveal ? (
        <TokenRevealDialog
          state={reveal}
          onClose={() => setReveal((prev) => (prev ? closeTokenReveal(prev) : null))}
        />
      ) : null}
    </Modal>
  )
}
