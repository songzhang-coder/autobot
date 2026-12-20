/**
 * Context 占用圆环（composer meta）+ Context Usage 插件页签。
 * 权威来自会话状态快照（progress / sessions.context_usage）；打开页签拉接口刷新。
 * 分项条 / 图例可点：展开对应 System 正文；Conversation 展示近期消息正文预览。
 */

import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  DEFAULT_CONTEXT_WINDOW_TOKENS,
  formatContextPercent,
  formatSharePercent,
  formatTokenCount,
  parseContextUsage,
  type ContextUsage,
  type ContextUsageCategory,
} from '@/features/chat/contextUsage'
import { parseApiResponse } from '@/shared/api'
import { sessionApiUrl } from '@/shared/sessionApiUrl'
import { contextUsageFailureText } from './contextUsageFailureText'
import { HostMetaTabShell } from './HostMetaTabs'

const conversationColor = 'rgb(248,113,113)'

type SystemSection = {
  id: string
  title: string
  body: string
}

type MessageSummary = {
  index: number
  role: string
  type?: string
  preview?: string
  isMeta?: boolean
}

type ContextDetail = {
  sections: SystemSection[]
  messageCount: number
  messagesSummary: MessageSummary[]
  contextUsage: ContextUsage | null
  sectionsError: string
}

async function fetchContextDetail(sessionId: string): Promise<ContextDetail> {
  const res = await fetch(sessionApiUrl('/api/sessions/context', sessionId), {
    credentials: 'include',
  })
  const body = await parseApiResponse<{
    sections?: SystemSection[]
    messageCount?: number
    messagesSummary?: MessageSummary[]
    contextUsage?: unknown
    sectionsError?: string
  }>(res)
  return {
    sections: Array.isArray(body.sections) ? body.sections : [],
    messageCount: Number.isFinite(Number(body.messageCount)) ? Number(body.messageCount) : 0,
    messagesSummary: Array.isArray(body.messagesSummary) ? body.messagesSummary : [],
    contextUsage: parseContextUsage(body.contextUsage),
    sectionsError: String(body.sectionsError || '').trim(),
  }
}

/** 直播占用常只有总量：先合成 Conversation 单桶，避免等接口才出图。 */
function withDisplayCategories(usage: ContextUsage | null): ContextUsage | null {
  if (!usage) return null
  if (usage.categories.length) return usage
  if (usage.totalTokens <= 0) return usage
  return {
    ...usage,
    categories: [
      {
        id: 'conversation',
        name: 'Conversation',
        tokens: usage.totalTokens,
        color: conversationColor,
      },
    ],
  }
}

/** 分项丰富度：带 System 等分项的优先于 Conversation 单桶。 */
function categoryRichness(usage: ContextUsage | null): number {
  if (!usage?.categories.length) return 0
  const system = usage.categories.filter(
    (cat) => cat.id !== 'conversation' && cat.name.toLowerCase() !== 'conversation',
  ).length
  return system * 10 + usage.categories.length
}

/** 接口分项 + 直播：优先更完整的分项；总量取更新的一侧。 */
function mergeLiveUsage(fetched: ContextUsage | null, live: ContextUsage | null): ContextUsage | null {
  if (!fetched) return live
  if (!live) return fetched
  const base = categoryRichness(fetched) >= categoryRichness(live) ? fetched : live
  const totalTokens = Math.max(fetched.totalTokens, live.totalTokens)
  const rawMaxTokens = live.rawMaxTokens > 0 ? live.rawMaxTokens : fetched.rawMaxTokens
  const percentage =
    live.totalTokens >= fetched.totalTokens && live.percentage > 0
      ? live.percentage
      : base.percentage
  if (totalTokens <= base.totalTokens || !base.categories.length) {
    return { ...base, totalTokens, rawMaxTokens, percentage }
  }
  const categories = base.categories.map((cat) => ({ ...cat }))
  const convIdx = categories.findIndex(
    (cat) => cat.id === 'conversation' || cat.name.toLowerCase() === 'conversation',
  )
  const delta = totalTokens - base.totalTokens
  if (convIdx >= 0) {
    categories[convIdx] = {
      ...categories[convIdx],
      tokens: categories[convIdx].tokens + delta,
    }
  } else {
    categories.push({
      id: 'conversation',
      name: 'Conversation',
      tokens: delta,
      color: conversationColor,
    })
  }
  return { totalTokens, rawMaxTokens, percentage, categories }
}

export function ContextRing({
  percentage,
  size = 18,
}: {
  percentage: number | null
  size?: number
}) {
  const r = (size - 2.5) / 2
  const c = 2 * Math.PI * r
  const p = percentage == null ? 0 : Math.max(0, Math.min(100, percentage))
  const dash = (p / 100) * c
  return (
    <svg
      className="host-context-ring"
      width={size}
      height={size}
      viewBox={`0 0 ${size} ${size}`}
      aria-hidden
    >
      <circle
        className="host-context-ring-track"
        cx={size / 2}
        cy={size / 2}
        r={r}
        fill="none"
        strokeWidth="2"
      />
      <circle
        className="host-context-ring-value"
        cx={size / 2}
        cy={size / 2}
        r={r}
        fill="none"
        strokeWidth="2"
        strokeDasharray={`${dash} ${c}`}
        strokeLinecap="round"
        transform={`rotate(-90 ${size / 2} ${size / 2})`}
      />
    </svg>
  )
}

type HostContextRingButtonProps = {
  sessionId?: string
  usage: ContextUsage | null
  active?: boolean
  onClick: () => void
}

/** composer meta：只显示圆环；草稿无会话时也显示空环。 */
export function HostContextRingButton({
  sessionId: _sessionId,
  usage,
  active = false,
  onClick,
}: HostContextRingButtonProps) {
  const label = formatContextPercent(usage)
  return (
    <button
      type="button"
      className={'host-context-usage-btn' + (active ? ' is-active' : '')}
      aria-label={`Context ${label}`}
      aria-pressed={active}
      title="Context Usage"
      onClick={onClick}
    >
      <ContextRing percentage={usage?.percentage ?? null} />
    </button>
  )
}

type HostContextPanelProps = {
  sessionId: string
  usage: ContextUsage | null
}

/** 插件页签：Context Usage 分项 + 点击查看正文。 */
export function HostContextPanel({ sessionId, usage }: HostContextPanelProps) {
  const sid = String(sessionId || '').trim()
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [detail, setDetail] = useState<ContextDetail | null>(null)
  const [selectedId, setSelectedId] = useState<string>('')

  const live = withDisplayCategories(mergeLiveUsage(detail?.contextUsage ?? null, usage))
  const categories = live?.categories || []
  const maxTokens = live?.rawMaxTokens || DEFAULT_CONTEXT_WINDOW_TOKENS

  const selectedContent = useMemo(() => {
    if (!selectedId) return null
    if (selectedId === 'conversation') {
      return {
        kind: 'conversation' as const,
        title: 'Conversation',
        messageCount: detail?.messageCount ?? 0,
        messages: detail?.messagesSummary ?? [],
      }
    }
    const hit = detail?.sections.find((s) => s.id === selectedId)
    return {
      kind: 'section' as const,
      title: hit?.title || categories.find((c) => c.id === selectedId)?.name || selectedId,
      body: hit?.body ?? '',
      loading: !detail && loading,
    }
  }, [selectedId, detail, categories, loading])

  const toggle = useCallback((id: string) => {
    setSelectedId((prev) => (prev === id ? '' : id))
  }, [])

  const load = useCallback(async () => {
    if (!sid) return
    setLoading(true)
    setError('')
    try {
      setDetail(await fetchContextDetail(sid))
        } catch (err) {
      setDetail(null)
      setError(contextUsageFailureText(err))
    } finally {
      setLoading(false)
    }
  }, [sid])

  useEffect(() => {
    void load()
  }, [load])

  // 有 Conversation 分项时默认展开，方便看正文。
  useEffect(() => {
    if (selectedId) return
    if (!categories.some((cat) => cat.id === 'conversation')) return
    setSelectedId('conversation')
  }, [categories, selectedId])

  const pctLabel =
    live && live.percentage > 0
      ? `${Number.isInteger(live.percentage) ? live.percentage : live.percentage.toFixed(1)}% Full`
      : '0% Full'
  const tokenLabel = live
    ? `~${formatTokenCount(live.totalTokens)} / ${formatTokenCount(live.rawMaxTokens)} Tokens`
    : '— Tokens'

  return (
    <HostMetaTabShell title="Context" icon="pie-chart" toolbar={false} bodyClassName="is-context-usage">
      <div className="host-context-usage-page" role="region" aria-label="Context Usage">
        {!sid ? (
          <p className="host-context-usage-hint">发第一条消息后开始统计</p>
        ) : null}
        {sid && !live && loading ? <p className="host-context-usage-hint">加载中…</p> : null}
        {sid && error && !live ? <p className="host-context-usage-error">{error}</p> : null}
        {sid && !error && detail?.sectionsError ? (
          <p className="host-context-usage-hint">{detail.sectionsError}</p>
        ) : null}

        {sid && live ? (
          <>
            <div className="host-context-usage-stats">
              <span>{pctLabel}</span>
              <span>{tokenLabel}</span>
            </div>

            <div className="host-context-usage-bar" role="list" aria-label="占用分项">
              {categories.map((cat) => {
                const width = Math.max(0.4, (cat.tokens / maxTokens) * 100)
                return (
                  <button
                    key={cat.id || cat.name}
                    type="button"
                    role="listitem"
                    className={
                      'host-context-usage-seg' + (selectedId === cat.id ? ' is-selected' : '')
                    }
                    style={{ flex: `0 0 ${width}%`, background: cat.color }}
                    title={`${cat.name}: ${formatTokenCount(cat.tokens)} · ${formatSharePercent(cat.tokens, maxTokens)}`}
                    aria-pressed={selectedId === cat.id}
                    onClick={() => toggle(cat.id)}
                  />
                )
              })}
              <div
                className="host-context-usage-seg-rest"
                style={{
                  flex: `1 1 ${Math.max(0, 100 - Math.min(100, ((live.totalTokens || 0) / maxTokens) * 100))}%`,
                }}
              />
            </div>

            <ul className="host-context-usage-legend">
              {categories.map((cat) => (
                <CategoryRow
                  key={cat.id || cat.name}
                  cat={cat}
                  maxTokens={maxTokens}
                  selected={selectedId === cat.id}
                  onSelect={() => toggle(cat.id)}
                  content={selectedId === cat.id ? selectedContent : null}
                />
              ))}
              {!categories.length && loading ? (
                <li className="host-context-usage-hint">加载分项…</li>
              ) : null}
              {!categories.length && !loading ? (
                <li className="host-context-usage-hint">暂无占用数据</li>
              ) : null}
            </ul>
            {error ? <p className="host-context-usage-error">{error}</p> : null}
          </>
        ) : null}
      </div>
    </HostMetaTabShell>
  )
}

type SelectedContent =
  | {
      kind: 'section'
      title: string
      body: string
      loading?: boolean
    }
  | {
      kind: 'conversation'
      title: string
      messageCount: number
      messages: MessageSummary[]
    }
  | null

function CategoryRow({
  cat,
  maxTokens,
  selected,
  onSelect,
  content,
}: {
  cat: ContextUsageCategory
  maxTokens: number
  selected: boolean
  onSelect: () => void
  content: SelectedContent
}) {
  const share = formatSharePercent(cat.tokens, maxTokens)
  return (
    <li className={'host-context-usage-legend-item' + (selected ? ' is-selected' : '')}>
      <button
        type="button"
        className={'host-context-usage-legend-row' + (selected ? ' is-selected' : '')}
        aria-expanded={selected}
        onClick={onSelect}
      >
        <span className="host-context-usage-swatch" style={{ background: cat.color }} />
        <span className="host-context-usage-legend-name">{cat.name}</span>
        <span className="host-context-usage-legend-tokens">{formatTokenCount(cat.tokens)}</span>
        <span className="host-context-usage-legend-share">{share}</span>
      </button>
      {selected ? <CategoryDetail content={content} /> : null}
    </li>
  )
}

function CategoryDetail({ content }: { content: SelectedContent }) {
  if (!content) {
    return <p className="host-context-usage-hint host-context-selected-hint">加载中…</p>
  }
  if (content.kind === 'conversation') {
    return (
      <div className="host-context-selected-panel host-context-conversation-panel">
        <div className="host-context-selected-head">
          <span>{content.title}</span>
          <span className="host-context-section-meta">{content.messageCount.toLocaleString()} 条</span>
          <span className="host-context-section-meta">近 {content.messages.length} 条</span>
        </div>
        {content.messages.length ? (
          <ul className="host-context-message-list">
            {content.messages.map((row) => (
              <li key={row.index} className="host-context-message-row">
                <div className="host-context-message-meta">
                  <span className="host-context-history-role">{row.role}</span>
                  <span className="host-context-section-meta">#{row.index}</span>
                  {row.isMeta ? <span className="host-context-section-meta">meta</span> : null}
                  {row.type && row.type !== row.role ? (
                    <span className="host-context-section-meta">{row.type}</span>
                  ) : null}
                </div>
                <pre className="host-context-message-preview">
                  {row.preview?.trim() || '（无正文）'}
                </pre>
              </li>
            ))}
          </ul>
        ) : (
          <p className="host-context-usage-hint">暂无对话消息</p>
        )}
      </div>
    )
  }
  if (content.loading) {
    return <p className="host-context-usage-hint host-context-selected-hint">加载中…</p>
  }
  return (
    <div className="host-context-selected-panel">
      <pre className="host-context-selected-body">{content.body || '（空）'}</pre>
    </div>
  )
}
