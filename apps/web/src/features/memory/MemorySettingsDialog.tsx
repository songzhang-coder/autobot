import { useCallback, useEffect, useMemo, useState } from 'react'
import { Button, Codicon, EmptyState, LoadingState, Modal } from '@/shared/ui'
import { listNodeBots, listNodes } from '@/features/v2-nodes/api'
import { createMemory, forgetMemory, listMemories, updateMemory, type MemoryRow } from './api'
import {
  MEMORY_LAYERS,
  formatMemoryAbsoluteTime,
  formatMemoryRelativeTime,
  memoryEmptyHint,
  memoryLayerHint,
  memoryLayerLabel,
  memorySourceLabel,
  memoryValidationError,
  normalizeMemoryLayer,
} from './memoryModel'
import { memoryFailureText, memoryHttpFailureText } from './memoryFailureText'
import './memory.css'

type MemoryCandidate = {
  nodeId: string
  nodeName: string
  botId: string
  botTitle: string
}

const DEFAULT_LIMIT = 50

/** Web 记忆页（/settings/memory）：查看/搜索/新建/编辑/忘记 runtime 本地记忆。 */
export function MemorySettingsDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [candidates, setCandidates] = useState<MemoryCandidate[]>([])
  const [candidatesLoading, setCandidatesLoading] = useState(false)
  const [candidatesError, setCandidatesError] = useState('')
  const [selectedKey, setSelectedKey] = useState('')

  const [layerFilter, setLayerFilter] = useState('all')
  const [queryInput, setQueryInput] = useState('')
  const [appliedQuery, setAppliedQuery] = useState('')
  const [items, setItems] = useState<MemoryRow[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [actionError, setActionError] = useState('')
  const [notice, setNotice] = useState('')

  const [createLayer, setCreateLayer] = useState('profile')
  const [createKey, setCreateKey] = useState('')
  const [createContent, setCreateContent] = useState('')
  const [createError, setCreateError] = useState('')
  const [creating, setCreating] = useState(false)

  const [editingId, setEditingId] = useState('')
  const [editLayer, setEditLayer] = useState('profile')
  const [editKey, setEditKey] = useState('')
  const [editContent, setEditContent] = useState('')
  const [editError, setEditError] = useState('')
  const [saving, setSaving] = useState(false)

  const [forgettingId, setForgettingId] = useState('')
  const [forgetBusyId, setForgetBusyId] = useState('')

  const selected = useMemo(
    () => candidates.find((row) => `${row.nodeId}::${row.botId}` === selectedKey) || candidates[0],
    [candidates, selectedKey],
  )

  const loadCandidates = useCallback(async () => {
    setCandidatesLoading(true)
    setCandidatesError('')
    try {
      const nodes = await listNodes()
      const out: MemoryCandidate[] = []
      for (const node of nodes) {
        try {
          const bots = await listNodeBots(node.nodeId)
          for (const bot of bots) {
            out.push({
              nodeId: node.nodeId,
              nodeName: node.name || node.nodeId,
              botId: bot.botId,
              botTitle: bot.title || bot.botId,
            })
          }
        } catch {
          /* 单个节点的助手列表读取失败不阻塞其它节点 */
        }
      }
      setCandidates(out)
      setSelectedKey((prev) => {
        if (prev && out.some((row) => `${row.nodeId}::${row.botId}` === prev)) return prev
        return out[0] ? `${out[0].nodeId}::${out[0].botId}` : ''
      })
    } catch (err) {
      setCandidatesError(memoryFailureText('load', err))
    } finally {
      setCandidatesLoading(false)
    }
  }, [])

  const loadMemories = useCallback(async () => {
    if (!selected) {
      setItems([])
      return
    }
    setLoading(true)
    setError('')
    try {
      const layer = layerFilter === 'all' ? undefined : normalizeMemoryLayer(layerFilter) || undefined
      const rows = await listMemories(selected.nodeId, {
        botId: selected.botId,
        layer,
        q: appliedQuery || undefined,
        limit: DEFAULT_LIMIT,
      })
      setItems(rows)
    } catch (err) {
      setItems([])
      setError(appliedQuery ? memoryFailureText('search', err) : memoryFailureText('load', err))
    } finally {
      setLoading(false)
    }
  }, [selected, layerFilter, appliedQuery])

  useEffect(() => {
    if (!open) return
    setActionError('')
    setNotice('')
    setEditingId('')
    setForgettingId('')
    void loadCandidates()
  }, [open, loadCandidates])

  useEffect(() => {
    if (!open) return
    void loadMemories()
  }, [open, loadMemories])

  const submitSearch = () => {
    const raw = queryInput.trim()
    if ([...raw].length > 200) {
      setError(memoryHttpFailureText('search', 400, '搜索词过长（上限 200 字符），请缩短搜索词后重试。'))
      return
    }
    setActionError('')
    setNotice('')
    setAppliedQuery(raw)
  }

  const clearFilters = () => {
    setQueryInput('')
    setAppliedQuery('')
    setLayerFilter('all')
  }

  const submitCreate = async () => {
    if (!selected) return
    setCreateError('')
    setActionError('')
    setNotice('')
    const localError = memoryValidationError({ layer: createLayer, key: createKey, content: createContent })
    if (localError) {
      setCreateError(localError)
      return
    }
    setCreating(true)
    try {
      await createMemory(selected.nodeId, {
        botId: selected.botId,
        layer: createLayer,
        key: createKey.trim(),
        content: createContent,
      })
      setCreateKey('')
      setCreateContent('')
      setNotice('已新建一条记忆（来源记为 web）。')
      await loadMemories()
    } catch (err) {
      setCreateError(memoryFailureText('create', err))
    } finally {
      setCreating(false)
    }
  }

  const startEdit = (row: MemoryRow) => {
    setEditingId(row.id)
    setEditLayer(row.layer)
    setEditKey(row.key)
    setEditContent(row.content)
    setEditError('')
    setActionError('')
    setNotice('')
  }

  const submitEdit = async (row: MemoryRow) => {
    if (!selected) return
    setEditError('')
    const localError = memoryValidationError({ layer: editLayer, key: editKey, content: editContent })
    if (localError) {
      setEditError(localError)
      return
    }
    setSaving(true)
    try {
      await updateMemory(selected.nodeId, row.id, {
        botId: selected.botId,
        layer: editLayer,
        key: editKey.trim(),
        content: editContent,
      })
      setEditingId('')
      setNotice('记忆已更新，原来源与创建时间保持不变。')
      await loadMemories()
    } catch (err) {
      setEditError(memoryFailureText('update', err))
    } finally {
      setSaving(false)
    }
  }

  const confirmForget = async (row: MemoryRow) => {
    if (!selected) return
    setForgetBusyId(row.id)
    setActionError('')
    setNotice('')
    try {
      const forgotten = await forgetMemory(selected.nodeId, row.id, selected.botId)
      setForgettingId('')
      setNotice(forgotten ? '已忘记这条记忆：检索与导出不再包含它。' : '这条记忆已不存在，列表已刷新。')
      await loadMemories()
    } catch (err) {
      setActionError(memoryFailureText('forget', err))
    } finally {
      setForgetBusyId('')
    }
  }

  const nowSec = Math.floor(Date.now() / 1000)
  const filtered = layerFilter !== 'all' || appliedQuery.trim() !== ''

  return (
    <Modal
      open={open}
      title="助手记忆"
      meta="查看、搜索、新建、编辑与忘记 runtime 本地记忆；数据只经节点代理访问，不落网关数据库。"
      size="xl"
      onClose={onClose}
      bodyClassName="mem-body"
    >
      <div className="mem-page">
        {candidatesLoading ? <LoadingState>正在加载助手列表…</LoadingState> : null}
        {candidatesError ? (
          <div className="mem-banner is-error" role="alert">
            {candidatesError}
          </div>
        ) : null}
        {!candidatesLoading && !candidatesError && candidates.length === 0 ? (
          <EmptyState>
            还没有已连接且分配了助手的 runtime 节点：请先到「Runtime 节点」页创建节点并启动设备上的
            AutoAI runtime，把助手分配给该节点后再回来管理记忆。
          </EmptyState>
        ) : null}
        {candidates.length > 0 ? (
          <>
            <div className="mem-toolbar">
              <label className="mem-field">
                <span>助手</span>
                <select
                  aria-label="选择助手"
                  value={selected ? `${selected.nodeId}::${selected.botId}` : ''}
                  onChange={(event) => {
                    setSelectedKey(event.target.value)
                    setEditingId('')
                    setForgettingId('')
                    setActionError('')
                    setNotice('')
                  }}
                >
                  {candidates.map((row) => (
                    <option key={`${row.nodeId}::${row.botId}`} value={`${row.nodeId}::${row.botId}`}>
                      {row.botTitle}（{row.nodeName}）
                    </option>
                  ))}
                </select>
              </label>
              <label className="mem-field">
                <span>记忆层</span>
                <select
                  aria-label="按记忆层筛选"
                  value={layerFilter}
                  onChange={(event) => setLayerFilter(event.target.value)}
                >
                  <option value="all">全部记忆层</option>
                  {MEMORY_LAYERS.map((row) => (
                    <option key={row.value} value={row.value}>
                      {row.label}
                    </option>
                  ))}
                </select>
              </label>
              <label className="mem-field mem-field-grow">
                <span>搜索记忆</span>
                <input
                  aria-label="搜索记忆"
                  value={queryInput}
                  placeholder="输入关键词（支持中文 2 字以上模糊匹配）"
                  onChange={(event) => setQueryInput(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter') {
                      event.preventDefault()
                      submitSearch()
                    }
                  }}
                />
              </label>
              <div className="mem-toolbar-actions">
                <Button size="sm" variant="primary" onClick={submitSearch}>
                  搜索
                </Button>
                <Button size="sm" onClick={clearFilters}>
                  清除筛选
                </Button>
                <Button size="sm" onClick={() => void loadMemories()} loading={loading}>
                  刷新
                </Button>
              </div>
            </div>
            {selected ? (
              <p className="mem-hint">
                当前助手：{selected.botTitle}（{selected.botId}）· 节点：{selected.nodeName}（{selected.nodeId}
                ）· 每次最多显示 {DEFAULT_LIMIT} 条
                {appliedQuery ? ` · 搜索词：${appliedQuery}` : ''}
                {layerFilter !== 'all' ? ` · 记忆层：${memoryLayerLabel(layerFilter)}` : ''}
              </p>
            ) : null}
            {actionError ? (
              <div className="mem-banner is-error" role="alert">
                {actionError}
              </div>
            ) : null}
            {notice ? (
              <div className="mem-banner is-ok" role="status">
                {notice}
              </div>
            ) : null}
            {error ? (
              <div className="mem-banner is-error" role="alert">
                {error}
              </div>
            ) : null}
            {loading ? (
              <LoadingState>正在加载记忆…</LoadingState>
            ) : items.length === 0 && !error ? (
              <EmptyState>{memoryEmptyHint({ filtered, query: appliedQuery })}</EmptyState>
            ) : (
              <ul className="mem-list">
                {items.map((row) => (
                  <li key={row.id} className="mem-card">
                    {editingId === row.id ? (
                      <div className="mem-edit">
                        <div className="mem-edit-row">
                          <label className="mem-field">
                            <span>记忆层</span>
                            <select
                              aria-label="编辑记忆层"
                              value={editLayer}
                              onChange={(event) => setEditLayer(event.target.value)}
                            >
                              {MEMORY_LAYERS.map((layer) => (
                                <option key={layer.value} value={layer.value}>
                                  {layer.label}
                                </option>
                              ))}
                            </select>
                          </label>
                          <label className="mem-field mem-field-grow">
                            <span>Key（可选，用于去重/稳定引用）</span>
                            <input
                              aria-label="编辑 key"
                              value={editKey}
                              maxLength={200}
                              onChange={(event) => setEditKey(event.target.value)}
                            />
                          </label>
                        </div>
                        <p className="mem-hint">{memoryLayerHint(editLayer)}</p>
                        <label className="mem-field">
                          <span>内容</span>
                          <textarea
                            aria-label="编辑记忆内容"
                            rows={4}
                            value={editContent}
                            onChange={(event) => setEditContent(event.target.value)}
                          />
                        </label>
                        {editError ? (
                          <div className="mem-banner is-error" role="alert">
                            {editError}
                          </div>
                        ) : null}
                        <div className="mem-card-actions">
                          <Button size="sm" variant="primary" loading={saving} onClick={() => void submitEdit(row)}>
                            保存修改
                          </Button>
                          <Button size="sm" onClick={() => setEditingId('')}>
                            取消
                          </Button>
                        </div>
                      </div>
                    ) : (
                      <>
                        <div className="mem-card-meta">
                          <span className="mem-layer-badge" title={memoryLayerHint(row.layer)}>
                            {memoryLayerLabel(row.layer)}
                          </span>
                          {row.key ? <span className="mem-key">key：{row.key}</span> : null}
                          <span className="mem-source">来源：{memorySourceLabel(row.source)}</span>
                          {row.provenance ? (
                            <span className="mem-provenance">来源说明：{row.provenance}</span>
                          ) : null}
                        </div>
                        <pre className="mem-content">{row.content}</pre>
                        <div className="mem-card-foot">
                          <span className="mem-time" title={`更新时间（UTC）：${formatMemoryAbsoluteTime(row.updatedAt)}`}>
                            更新于 {formatMemoryRelativeTime(row.updatedAt, nowSec)}（
                            {formatMemoryAbsoluteTime(row.updatedAt)}）
                          </span>
                          {row.createdAt && row.createdAt !== row.updatedAt ? (
                            <span className="mem-time" title={`创建时间（UTC）：${formatMemoryAbsoluteTime(row.createdAt)}`}>
                              创建于 {formatMemoryAbsoluteTime(row.createdAt)}
                            </span>
                          ) : null}
                          <div className="mem-card-actions">
                            <Button size="sm" onClick={() => startEdit(row)} disabled={saving || forgetBusyId === row.id}>
                              编辑
                            </Button>
                            {forgettingId === row.id ? (
                              <>
                                <Button
                                  size="sm"
                                  variant="danger"
                                  loading={forgetBusyId === row.id}
                                  onClick={() => void confirmForget(row)}
                                >
                                  确认忘记
                                </Button>
                                <Button size="sm" onClick={() => setForgettingId('')}>
                                  取消
                                </Button>
                              </>
                            ) : (
                              <Button size="sm" onClick={() => setForgettingId(row.id)}>
                                忘记
                              </Button>
                            )}
                          </div>
                        </div>
                      </>
                    )}
                  </li>
                ))}
              </ul>
            )}

            <section className="mem-create" aria-label="新建记忆">
              <h3 className="mem-section-title">
                <Codicon name="database" size={14} /> 新建一条记忆
              </h3>
              <div className="mem-edit-row">
                <label className="mem-field">
                  <span>记忆层</span>
                  <select
                    aria-label="新建记忆层"
                    value={createLayer}
                    onChange={(event) => setCreateLayer(event.target.value)}
                  >
                    {MEMORY_LAYERS.map((layer) => (
                      <option key={layer.value} value={layer.value}>
                        {layer.label}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="mem-field mem-field-grow">
                  <span>Key（可选）</span>
                  <input
                    aria-label="新建 key"
                    value={createKey}
                    maxLength={200}
                    placeholder="例如 lang / coding-style"
                    onChange={(event) => setCreateKey(event.target.value)}
                  />
                </label>
              </div>
              <p className="mem-hint">{memoryLayerHint(createLayer)}</p>
              <label className="mem-field">
                <span>内容</span>
                <textarea
                  aria-label="新建记忆内容"
                  rows={3}
                  value={createContent}
                  placeholder="例如：用户偏好中文回复，代码评审先给结论再列依据。"
                  onChange={(event) => setCreateContent(event.target.value)}
                />
              </label>
              {createError ? (
                <div className="mem-banner is-error" role="alert">
                  {createError}
                </div>
              ) : null}
              <div className="mem-card-actions">
                <Button size="sm" variant="primary" loading={creating} onClick={() => void submitCreate()}>
                  新建记忆
                </Button>
                <span className="mem-hint">来源固定记为「网页（web）」，不会伪造成智能体写入。</span>
              </div>
            </section>
          </>
        ) : null}
      </div>
    </Modal>
  )
}
