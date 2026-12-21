/**
 * 云桌物理机机群：列表、签发加入命令、排水/退役/拉镜像。
 */
import { useCallback, useEffect, useState } from 'react'
import { toast } from './plugin-sdk'
import { responseErrorText } from '@/shared/api'
import { deskNodeStatusLabel } from './deskFleetModel'
import { deskFleetLoadErrorText } from './deskFleetLoadErrorText'
import { deskFleetActionFailureText } from './deskFleetActionFailureText'
import { useConfirm } from './ConfirmDialog'

type DeskNode = {
  nodeId: string
  site: string
  publishHost: string
  addr: string
  maxDesks: number
  runningDesks: number
  status: string
  desktopImage?: string
  workerVersion?: string
  lastHeartbeat?: string
}

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  })
    if (!res.ok) {
    const err = new Error(await responseErrorText(res)) as Error & { status?: number }
    // 保留 HTTP 状态：面板据此区分「网关过旧/无权限/5xx」，而不是一律静默成空列表。
    err.status = res.status
    throw err
  }
  return (await res.json()) as T
}

export function DeskFleetPanel() {
  const confirm = useConfirm()
  const [nodes, setNodes] = useState<DeskNode[]>([])
  const [defaultSite, setDefaultSite] = useState('default')
  const [localPublish, setLocalPublish] = useState('')
    const [installCmd, setInstallCmd] = useState('')
  const [busy, setBusy] = useState(false)
  const [loadError, setLoadError] = useState('')

  const refresh = useCallback(async () => {
    try {
      const data = await api<{
        nodes: DeskNode[]
        defaultSite: string
        local?: { publishHost?: string }
      }>('/api/desk/nodes')
            setNodes(data.nodes || [])
      setDefaultSite(data.defaultSite || 'default')
      setLocalPublish(data.local?.publishHost || '')
      setLoadError('')
    } catch (e) {
      // 旧网关缺接口/无权限/5xx 时不再静默成「暂无 Worker」，给出中文原因与重试。
      const status = typeof (e as { status?: unknown })?.status === 'number' ? (e as { status: number }).status : undefined
      setLoadError(deskFleetLoadErrorText({ status, message: e instanceof Error ? e.message : String(e ?? '') }))
      setNodes([])
    }
  }, [])

  useEffect(() => {
    void refresh()
    const t = setInterval(() => void refresh(), 15000)
    return () => clearInterval(t)
  }, [refresh])

  const addNode = async () => {
    setBusy(true)
    try {
      const data = await api<{ install: string; site: string }>('/api/desk/nodes', {
        method: 'POST',
        body: JSON.stringify({ site: defaultSite }),
      })
      setInstallCmd(data.install || '')
      toast('已签发加入命令，复制到 Ubuntu 24.04 物理机执行')
      await refresh()
    } catch (e) {
      toast(deskFleetActionFailureText('add-node', e), 'error')
    } finally {
      setBusy(false)
    }
  }

  const act = async (nodeId: string, action: 'drain' | 'retire' | 'pull-image') => {
    const labels = { drain: '排水并迁移', retire: '退役', 'pull-image': '拉取镜像' }
    if (
      !(await confirm({
        title: labels[action],
        message: `确认对节点 ${nodeId} 执行「${labels[action]}」？`,
        confirmLabel: labels[action],
        danger: action === 'retire',
      }))
    ) {
      return
    }
    setBusy(true)
    try {
      await api(`/api/desk/nodes/${encodeURIComponent(nodeId)}/${action}`, {
        method: 'POST',
        body: action === 'pull-image' ? JSON.stringify({ image: 'autoai/user-desktop:latest' }) : undefined,
      })
      toast('已提交')
      await refresh()
    } catch (e) {
      toast(deskFleetActionFailureText(action, e), 'error')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="pc-desk-fleet" style={{ marginTop: 24 }}>
      <h3 className="pc-section-title">云桌物理机机群</h3>
      <p className="pc-setting-hint">
        Worker 须为 Ubuntu 24.04；不挂宿主 docker.sock。本机供给节点 id=local
        {localPublish ? `（publish ${localPublish}）` : ''}。默认 site：{defaultSite}
      </p>
      <div style={{ display: 'flex', gap: 8, marginBottom: 12 }}>
        <button type="button" className="pc-btn" disabled={busy} onClick={() => void addNode()}>
          添加节点（签发安装命令）
        </button>
        <button type="button" className="pc-btn pc-btn-ghost" disabled={busy} onClick={() => void refresh()}>
          刷新
        </button>
      </div>
      {installCmd ? (
        <div className="pc-install-cmd" style={{ marginBottom: 12 }}>
          <code style={{ display: 'block', whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>{installCmd}</code>
          <button
            type="button"
            className="pc-btn pc-btn-ghost"
            onClick={() => {
              void navigator.clipboard.writeText(installCmd)
              toast('已复制')
            }}
          >
            复制
          </button>
        </div>
      ) : null}
            {loadError ? (
        <div className="pc-error" role="alert">
          <p>{loadError}</p>
          <button type="button" className="pc-btn pc-btn-ghost" onClick={() => void refresh()}>
            重试
          </button>
        </div>
      ) : nodes.length === 0 ? (
        <p className="pc-setting-hint">暂无远程 Worker；云桌仍可落在网关本机（local）。</p>
      ) : (
        <ul className="pc-terminal-list">
          {nodes.map((n) => (
            <li key={n.nodeId} className="pc-terminal-row">
              <div className="pc-terminal-main">
                <strong>{n.nodeId}</strong>
                <span className="pc-terminal-meta">
                  {deskNodeStatusLabel(n.status)} · site={n.site} · {n.runningDesks}/{n.maxDesks} · {n.publishHost || n.addr}
                  {n.workerVersion ? ` · worker ${n.workerVersion}` : ''}
                </span>
              </div>
              <div className="pc-terminal-actions">
                <button type="button" className="pc-btn pc-btn-ghost" disabled={busy || n.status === 'retired'} onClick={() => void act(n.nodeId, 'pull-image')}>
                  拉镜像
                </button>
                <button type="button" className="pc-btn pc-btn-ghost" disabled={busy || n.status === 'retired'} onClick={() => void act(n.nodeId, 'drain')}>
                  排水
                </button>
                <button type="button" className="pc-btn pc-btn-ghost" disabled={busy || n.status === 'retired'} onClick={() => void act(n.nodeId, 'retire')}>
                  退役
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
