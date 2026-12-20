import { useEffect, useMemo, useState, useSyncExternalStore, type MouseEvent } from 'react'
import { Codicon, DS_ICON_SM, Input, LoadingState } from '@/shared/ui'
import { renderTranscriptMarkdown } from '@/features/chat/ws/ChatTranscriptMarkup'
import type { HostTabType } from '@/features/plugin-host/hostContentTabs'
import { HelpFeedbackForm } from './HelpFeedbackForm'
import { helpDocsErrorText } from './helpDocsErrorText'
import { fetchHelpPluginDocs, helpPluginDocsScopeReady, type HelpPluginDoc } from './helpApi'
import { pluginRequestScopeKey, subscribePluginRequestScope } from '@/features/plugins/contributionHost'
import {
  PLATFORM_DOCS,
  PLATFORM_DOC_GROUPS,
  type PlatformDoc,
} from './platformDocs'

export const HELP_TAB_TYPE_ID = 'builtin:help'

export const HELP_TAB_TYPE: HostTabType = {
  id: HELP_TAB_TYPE_ID,
  title: '帮助',
  icon: 'question',
}

type Section = 'docs' | 'feedback'

type DocEntry =
  | {
      id: string
      kind: 'platform'
      group: PlatformDoc['group']
      title: string
      lead: string
      markdown: string
      keywords: string
    }
  | {
      id: string
      kind: 'plugin'
      title: string
      lead: string
      markdown: string
      name: string
      keywords: string
    }

function platformEntries(): DocEntry[] {
  return PLATFORM_DOCS.map((row) => ({
    id: row.id,
    kind: 'platform' as const,
    group: row.group,
    title: row.title,
    lead: row.lead,
    markdown: row.markdown,
    keywords: row.keywords,
  }))
}

function pluginEntries(plugins: HelpPluginDoc[]): DocEntry[] {
  return plugins.map((row) => ({
    id: 'plugin:' + row.name,
    kind: 'plugin' as const,
    title: row.displayName || row.name,
    lead: '已安装插件的用法说明',
    markdown: row.markdown,
    name: row.name,
    keywords: row.name + ' ' + (row.displayName || ''),
  }))
}

function matchesQuery(row: DocEntry, q: string): boolean {
  const hay = (
    row.title +
    ' ' +
    row.lead +
    ' ' +
    row.keywords +
    ' ' +
    row.markdown
  ).toLowerCase()
  return hay.includes(q)
}

export function HostHelpPanel({ active }: { active: boolean }) {
  const [section, setSection] = useState<Section>('docs')
  const [plugins, setPlugins] = useState<HelpPluginDoc[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [selectedId, setSelectedId] = useState(PLATFORM_DOCS[0]?.id || 'overview')
  const [query, setQuery] = useState('')
  // 刷新后帮助页签可能先于助手和工作环境就绪；范围变化后重新拉插件用法。
  const scopeKey = useSyncExternalStore(
    subscribePluginRequestScope,
    pluginRequestScopeKey,
    pluginRequestScopeKey,
  )

  useEffect(() => {
    if (!active) return
    let cancelled = false
    setError(null)
    if (!helpPluginDocsScopeReady()) {
      setPlugins([])
      setLoading(false)
      return
    }
    setLoading(true)
    void fetchHelpPluginDocs()
      .then((rows) => {
        if (cancelled) return
        setPlugins(rows)
      })
      .catch((err) => {
        if (cancelled) return
        setError(err)
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [active, scopeKey, reloadKey])

  const errorText = error ? helpDocsErrorText(error) : ''

  const entries = useMemo<DocEntry[]>(
    () => [...platformEntries(), ...pluginEntries(plugins)],
    [plugins],
  )

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return entries
    return entries.filter((row) => matchesQuery(row, q))
  }, [entries, query])

  useEffect(() => {
    if (!filtered.some((row) => row.id === selectedId)) {
      setSelectedId(filtered[0]?.id || PLATFORM_DOCS[0]?.id || 'overview')
    }
  }, [filtered, selectedId])

  const selected = entries.find((row) => row.id === selectedId) || entries[0]
  const html = useMemo(
    () => (selected ? renderTranscriptMarkdown(selected.markdown) : ''),
    [selected],
  )

  const platformFiltered = filtered.filter((row) => row.kind === 'platform')
  const pluginFiltered = filtered.filter((row) => row.kind === 'plugin')

  const onDocClick = (ev: MouseEvent<HTMLElement>) => {
    const anchor = (ev.target as HTMLElement | null)?.closest?.('a')
    if (!anchor) return
    const href = anchor.getAttribute('href') || ''
    const match = /^#doc:([a-z0-9-]+)$/i.exec(href)
    if (!match) return
    ev.preventDefault()
    const nextId = match[1]
    if (entries.some((row) => row.id === nextId)) {
      setSelectedId(nextId)
      setQuery('')
    }
  }

  return (
    <div className="host-help-panel">
      <div className="host-help-toolbar">
        <div className="host-help-segments" role="tablist" aria-label="帮助分区">
          <button
            type="button"
            role="tab"
            className={'host-help-segment' + (section === 'docs' ? ' is-active' : '')}
            aria-selected={section === 'docs'}
            onClick={() => setSection('docs')}
          >
            <Codicon name="book" size={DS_ICON_SM} />
            文档
          </button>
          <button
            type="button"
            role="tab"
            className={
              'host-help-segment' + (section === 'feedback' ? ' is-active' : '')
            }
            aria-selected={section === 'feedback'}
            onClick={() => setSection('feedback')}
          >
            <Codicon name="feedback" size={DS_ICON_SM} />
            反馈
          </button>
        </div>
      </div>
      {section === 'feedback' ? (
        <div className="host-help-body host-help-body-feedback">
          <HelpFeedbackForm />
        </div>
      ) : (
        <div className="host-help-body host-help-body-docs">
          <nav className="host-help-toc" aria-label="文档目录">
            <div className="host-help-toc-search-wrap">
              <Codicon
                name="search"
                size={DS_ICON_SM}
                className="host-help-toc-search-icon"
              />
              <Input
                size="sm"
                className="host-help-toc-search"
                value={query}
                onChange={(ev) => setQuery(ev.target.value)}
                placeholder="搜索文档"
                aria-label="搜索文档"
              />
            </div>
            <div className="host-help-toc-list">
              {loading ? <LoadingState label="加载插件文档…" /> : null}
              {errorText ? (
                <div className="host-inline-error host-help-toc-error" role="alert">
                  <span>{errorText}</span>
                  <button
                    type="button"
                    className="host-inline-error-btn"
                    onClick={() => setReloadKey((n) => n + 1)}
                  >
                    重试
                  </button>
                </div>
              ) : null}
              {!loading && !errorText && !filtered.length ? (
                <p className="host-help-toc-empty">无匹配文档</p>
              ) : null}
              {PLATFORM_DOC_GROUPS.map((group) => {
                const rows = platformFiltered.filter(
                  (row) => row.kind === 'platform' && row.group === group.id,
                )
                if (!rows.length) return null
                return (
                  <div key={group.id} className="host-help-toc-group">
                    <div className="host-help-toc-group-label">{group.label}</div>
                    {rows.map((row) => (
                      <TocItem
                        key={row.id}
                        row={row}
                        active={row.id === selectedId}
                        onSelect={setSelectedId}
                      />
                    ))}
                  </div>
                )
              })}
              {pluginFiltered.length ? (
                <div className="host-help-toc-group">
                  <div className="host-help-toc-group-label">已装插件</div>
                  {pluginFiltered.map((row) => (
                    <TocItem
                      key={row.id}
                      row={row}
                      active={row.id === selectedId}
                      onSelect={setSelectedId}
                    />
                  ))}
                </div>
              ) : null}
            </div>
          </nav>
          <article className="host-help-doc" onClick={onDocClick}>
            {selected ? (
              <div className="host-help-doc-inner">
                <header className="host-help-doc-head">
                  <span className="host-help-doc-kind">
                    {selected.kind === 'platform' ? '指南' : '插件'}
                  </span>
                  <h1 className="host-help-doc-title">{selected.title}</h1>
                  {selected.lead ? (
                    <p className="host-help-doc-lead">{selected.lead}</p>
                  ) : null}
                </header>
                <div
                  className="host-help-md"
                  dangerouslySetInnerHTML={{ __html: html }}
                />
              </div>
            ) : null}
          </article>
        </div>
      )}
    </div>
  )
}

function TocItem({
  row,
  active,
  onSelect,
}: {
  row: DocEntry
  active: boolean
  onSelect: (id: string) => void
}) {
  return (
    <button
      type="button"
      className={'host-help-toc-item' + (active ? ' is-active' : '')}
      onClick={() => onSelect(row.id)}
    >
      <Codicon
        name={row.kind === 'platform' ? 'file' : 'extensions'}
        size={DS_ICON_SM}
        className="host-help-toc-item-icon"
      />
      <span className="host-help-toc-item-label">{row.title}</span>
    </button>
  )
}
