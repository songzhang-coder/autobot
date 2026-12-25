import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  applyLocalGit,
  archivePlugin,
  fetchInstalledRows,
  fetchIsMaintainer,
  fetchLocalGit,
  fetchMe,
  fetchMergeRequestPage,
  fetchSettingsContributions,
  fetchStorePage,
  type BotScope,
  type MergeRequestItem,
  type PluginRow,
  type SettingsContribution,
} from './api'
import { ConfirmProvider, useConfirm } from './ConfirmDialog'
import { MergeRequestsView } from './MergeRequestsView'
import { MyPluginsView } from './MyPluginsView'
import { PluginCard } from './PluginCard'
import { toast } from './plugin-sdk'
import { pluginSectionFailureText } from './pluginSectionFailureText'
import { matchQuery } from './pluginRules'
import { filterSections, PluginSectionBody, toSections } from './SettingsView'
import { usePluginActions } from './usePluginActions'
import { WorkspaceManager } from './WorkspaceManager'
import { hasWorkspaceManagerSection } from './workspaceManagerFallback'
import './app.css'

export type BotPluginTocItem = { id: string; title: string }

export type BotSettingsTab = 'bot' | 'plugins' | 'installed' | 'store' | 'mrs'

type BotPluginSectionsProps = {
  botId: string
  terminal?: string
  pane: BotSettingsTab
  query: string
  focusPlugin: string
  focusSeq: number
  setAnchor: (id: string) => (el: HTMLElement | null) => void
  scrollTo: (id: string) => void
  onToc: (items: BotPluginTocItem[]) => void
  onPending: (count: number) => void
  onOpenSettings: (plugin: string) => void
}

/** 插件设置表单，以及本地、商店、待合并。bot 资料在助手设置页，不在这里。 */
export function BotPluginSections(props: BotPluginSectionsProps) {
  if (!props.botId) return null
  return (
    <ConfirmProvider key={props.botId}>
      <BotPluginSectionsBody {...props} />
    </ConfirmProvider>
  )
}

function BotPluginSectionsBody({
  botId,
  terminal,
  query,
  pane,
  focusPlugin,
  focusSeq,
  setAnchor,
  scrollTo,
  onToc,
  onPending,
  onOpenSettings,
}: BotPluginSectionsProps) {
  const confirm = useConfirm()
  const [contributions, setContributions] = useState<SettingsContribution[]>([])
  const [localRows, setLocalRows] = useState<PluginRow[]>([])
  const [localReady, setLocalReady] = useState(false)
  const [storeRows, setStoreRows] = useState<PluginRow[]>([])
  const [mrs, setMrs] = useState<MergeRequestItem[]>([])
  const [maintainer, setMaintainer] = useState(false)
  const [username, setUsername] = useState('')
  const [error, setError] = useState('')
  const [storeUnavailable, setStoreUnavailable] = useState(false)
  const [delistId, setDelistId] = useState('')
  const reloadSeq = useRef(0)

  const scope = useMemo<BotScope>(() => ({ botId, terminal: terminal || undefined }), [botId, terminal])

  /** 待合并数量只服务页签角标，打开设置时后台取一次。 */
  useEffect(() => {
    let cancelled = false
    void fetchMergeRequestPage('', 1)
      .then((requests) => {
        if (!cancelled) onPending(requests.total || requests.items.length)
      })
      .catch(() => {
        /* GitLab 未配置时角标取不到，不影响当前页签内容 */
      })
    return () => {
      cancelled = true
    }
  }, [botId, onPending])

  /** 按当前页签只拉这一页要用的接口。本地先出已装列表，git 状态随后补上。 */
  const reload = useCallback(async () => {
    const seq = ++reloadSeq.current
    const alive = () => seq === reloadSeq.current
    try {
      if (pane === 'plugins') {
        // 商店、合并请求依赖 GITLAB_*；未配置时它们失败，不应连带丢掉设置贡献与本地插件。
        const [settings, store, requests, canMaintain] = await Promise.allSettled([
          fetchSettingsContributions(scope),
          fetchStorePage('', 1, scope),
          fetchMergeRequestPage('', 1),
          fetchIsMaintainer(),
        ])
        if (!alive()) return
        setContributions(settings.status === 'fulfilled' ? settings.value : [])
        setStoreRows(store.status === 'fulfilled' ? store.value.items : [])
        const mrsPage = requests.status === 'fulfilled' ? requests.value : { items: [], total: 0 }
        setMrs(mrsPage.items)
        onPending(mrsPage.total || mrsPage.items.length)
        setMaintainer(canMaintain.status === 'fulfilled' ? canMaintain.value : false)
        const failed = [settings, store, requests].find((r) => r.status === 'rejected')
        setError(
          failed && failed.status === 'rejected'
            ? pluginSectionFailureText('load', failed.reason)
            : '',
        )
        setStoreUnavailable(store.status === 'rejected' || requests.status === 'rejected')
      }
      if (pane === 'installed') {
        const [settings, rows] = await Promise.all([
          fetchSettingsContributions(scope),
          fetchInstalledRows(scope),
        ])
        if (!alive()) return
        setContributions(settings)
        setLocalRows(rows)
        setLocalReady(true)
        setError('')
        setStoreUnavailable(false)
        const git = await fetchLocalGit(scope)
        if (!alive()) return
        setLocalRows(applyLocalGit(rows, git))
      }
      if (pane === 'store') {
        const [store, canMaintain] = await Promise.allSettled([
          fetchStorePage('', 1, scope),
          fetchIsMaintainer(),
        ])
        if (!alive()) return
        setStoreRows(store.status === 'fulfilled' ? store.value.items : [])
        setMaintainer(canMaintain.status === 'fulfilled' ? canMaintain.value : false)
        setError(
          store.status === 'rejected' ? pluginSectionFailureText('load', store.reason) : '',
        )
      }
      if (pane === 'mrs') {
        const [requests, me, canMaintain] = await Promise.allSettled([
          fetchMergeRequestPage('', 1),
          fetchMe().catch(() => ({ username: '', gitlabUrl: '', group: '', dir: '' })),
          fetchIsMaintainer(),
        ])
        if (!alive()) return
        const mrsPage = requests.status === 'fulfilled' ? requests.value : { items: [], total: 0 }
        setMrs(mrsPage.items)
        onPending(mrsPage.total || mrsPage.items.length)
        setUsername(me.status === 'fulfilled' ? me.value.username || '' : '')
        setMaintainer(canMaintain.status === 'fulfilled' ? canMaintain.value : false)
        setError(
          requests.status === 'rejected'
            ? pluginSectionFailureText('load', requests.reason)
            : '',
        )
      }
      if (pane === 'bot') {
        setError('')
      }
    } catch (err) {
      if (alive()) setError(pluginSectionFailureText('load', err))
    }
  }, [onPending, pane, scope])

  useEffect(() => {
    setLocalRows([])
    setLocalReady(false)
  }, [botId])

  useEffect(() => {
    void reload()
  }, [botId, reload])

  const { run, busyId } = usePluginActions(scope, reload)

  const sections = useMemo(
    () => filterSections(toSections(contributions), pane === 'plugins' ? query : ''),
    [contributions, pane, query],
  )
  const configurable = useMemo(
    () => new Set(contributions.map((row) => row.plugin)),
    [contributions],
  )
  const visibleStore = useMemo(
    () => storeRows.filter((row) => matchQuery(row, query)),
    [storeRows, query],
  )

  useEffect(() => {
    onToc(pane === 'plugins' ? sections.map((row) => ({ id: row.id, title: row.title })) : [])
  }, [onToc, pane, sections])

  useEffect(() => {
    if (pane !== 'plugins') return
    const name = focusPlugin.trim()
    if (!name) return
    const hit = sections.find((row) => row.plugin === name)
    if (hit) scrollTo(hit.id)
  }, [focusPlugin, focusSeq, pane, scrollTo, sections])

  const delist = async (row: PluginRow) => {
    const ok = await confirm({
      title: '下架插件',
      message: `归档仓库 ${row.name}？归档后商店不再展示，已安装的助手继续可用。`,
      confirmLabel: '下架',
    })
    if (!ok) return
    setDelistId(row.id)
    try {
      await archivePlugin(row.projectId)
      toast(`已下架「${row.displayName || row.name}」`, 'success')
      await reload()
    } catch (err) {
      toast(pluginSectionFailureText('delist', err), 'error')
    } finally {
      setDelistId('')
    }
  }

  return (
    <>
      {error ? (
        <div className="pc-error" role="alert">
          <p>{error}</p>
          <button type="button" onClick={() => void reload()}>
            重试加载
          </button>
        </div>
      ) : null}
      {pane === 'plugins' && !query.trim() && !sections.length && !error ? (
        <p className="pc-empty">这个助手还没有可配置的插件</p>
      ) : null}
      {pane === 'plugins' && storeUnavailable && !hasWorkspaceManagerSection(sections) ? (
        <section className="host-bot-settings-section">
          <h2 className="host-bot-settings-heading">远控</h2>
          <WorkspaceManager
            botId={botId}
            category="远控"
            title="工作环境"
            description="添加本机或云桌面、改名、解绑、打开远控。插件商店不可用时也在这里管理工作环境。"
          />
        </section>
      ) : null}
      {pane === 'plugins'
        ? sections.map((section) => (
            <section
              key={`${botId}:${section.id}`}
              className="host-bot-settings-section"
              ref={setAnchor(section.id)}
            >
              <h2 className="host-bot-settings-heading">{section.title}</h2>
              {section.description ? <p className="host-bot-settings-desc">{section.description}</p> : null}
              <PluginSectionBody section={section} scope={scope} />
            </section>
          ))
        : null}
      {pane === 'installed' ? (
        <MyPluginsView
          scope={scope}
          query={query}
          rows={localRows}
          ready={localReady}
          busyId={busyId}
          configurable={configurable}
          onAction={(action, row) => void run(action, row)}
          onOpen={onOpenSettings}
          onChanged={reload}
        />
      ) : null}
      {pane === 'store' ? (
        visibleStore.length ? (
          visibleStore.map((row) => (
            <PluginCard
              key={row.id}
              row={row}
              tab="store"
              busy={busyId === row.id}
              configurable={false}
              onAction={(action) => void run(action, row)}
              onOpen={() => onOpenSettings(row.name)}
            >
              {maintainer ? (
                <button
                  type="button"
                  className="pc-btn is-sm is-danger-ghost"
                  disabled={busyId === row.id || delistId !== ''}
                  onClick={() => void delist(row)}
                >
                  {delistId === row.id ? '下架中…' : '下架'}
                </button>
              ) : null}
            </PluginCard>
          ))
        ) : (
          <p className="pc-empty">{query.trim() ? '无匹配插件' : '暂无商店插件'}</p>
        )
      ) : null}
      {pane === 'mrs' ? (
        <MergeRequestsView
          filter={query}
          searching={query.trim().length > 0}
          maintainer={maintainer}
          username={username}
          items={mrs}
          onChanged={reload}
        />
      ) : null}
    </>
  )
}
