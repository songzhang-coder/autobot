import { EmptyState, LoadingState } from '@/shared/ui'
import type { NodeView } from './api'
import { previewNodeName } from './api'
import { nodeStatusView } from './nodeModel'

/** 左侧节点列表：在线状态、已分配 bot 数、令牌前缀。 */
export function NodeListPanel({
  nodes,
  selectedId,
  loading,
  error,
  onSelect,
}: {
  nodes: NodeView[]
  selectedId: string
  loading: boolean
  error: string
  onSelect: (node: NodeView) => void
}) {
    if (loading && nodes.length === 0)
    return (
      <LoadingState className="v2n-loading" label="正在加载节点…">
        正在加载节点…
      </LoadingState>
    )
  if (error && nodes.length === 0) {
    return (
      <EmptyState variant="error">
        <strong>节点加载失败</strong>
        <span>{error}</span>
      </EmptyState>
    )
  }
  if (nodes.length === 0) {
    return (
      <EmptyState variant="panel">
        <strong>还没有节点</strong>
        <span>先创建节点拿到令牌，再在本机执行安装命令把 runtime 连上网关。</span>
      </EmptyState>
    )
  }
  return (
    <ul className="v2n-list" aria-label="Runtime 节点列表">
      {nodes.map((node) => {
        const status = nodeStatusView(node)
        const active = node.id === selectedId
        return (
          <li key={node.id}>
            <button
              type="button"
              className={'v2n-list-item' + (active ? ' is-active' : '')}
              aria-pressed={active}
              onClick={() => onSelect(node)}
            >
              <span className="v2n-list-name">{previewNodeName(node.name || node.nodeId)}</span>
              <span className={'v2n-badge v2n-badge-' + status.tone}>{status.label}</span>
              <span className="v2n-list-meta">
                {node.assignedBotCount > 0 ? `${node.assignedBotCount} 个 bot` : '未分配 bot'}
              </span>
              {node.tokens?.[0]?.tokenPrefix ? (
                <code className="v2n-list-prefix">{node.tokens[0].tokenPrefix}…</code>
              ) : null}
            </button>
          </li>
        )
      })}
    </ul>
  )
}
