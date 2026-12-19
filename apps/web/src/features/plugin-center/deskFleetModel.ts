/**
 * 云桌物理机机群面板的展示模型：把后端节点状态与错误文案转成用户可读中文。
 */

const DESK_NODE_STATUS_LABELS: Record<string, string> = {
  ready: '就绪',
  draining: '排水迁移中',
  offline: '离线',
  retired: '已退役',
}

/** 节点状态中文标签；未知状态原样保留便于排查，空值给「未知状态」。 */
export function deskNodeStatusLabel(status: string): string {
  const raw = String(status || '').trim()
  if (!raw) return '未知状态'
  return DESK_NODE_STATUS_LABELS[raw.toLowerCase()] || raw
}
