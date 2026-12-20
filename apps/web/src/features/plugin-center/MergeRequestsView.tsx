import { useState } from 'react'
import { closeMergeRequest, mergeMergeRequest, type MergeRequestItem } from './api'
import { mergeRequestActionFailureText } from './mergeRequestActionFailureText'
import { useConfirm } from './ConfirmDialog'
import { matchQuery } from './pluginRules'
import { emit, pluginsChanged, toast } from './plugin-sdk'

type MergeRequestsViewProps = {
  /** 关键词短于服务端搜索下限时，在当前页内按它过滤。 */
  filter: string
  /** 正在搜索（决定空列表文案）。 */
  searching: boolean
  /** 我是插件群组的维护者。 */
  maintainer: boolean
  /** 我的 GitLab 用户名。 */
  username: string
  /** 当前页的合并请求。 */
  items: MergeRequestItem[]
  onChanged: () => Promise<void>
}

function timeLabel(iso: string): string {
  const t = new Date(iso)
  return Number.isNaN(t.getTime()) ? '' : t.toLocaleString('zh-CN', { hour12: false })
}

const keyOf = (item: MergeRequestItem) => item.references?.full || `${item.project_id}!${item.iid}`

/** 合并请求所属插件仓库名（references.full 形如 autoai-plugins/decide!3）。 */
const repoOf = (item: MergeRequestItem) => keyOf(item).split('!')[0].split('/').pop() || ''

/**
 * 「合并请求」：插件群组里打开的 GitLab 合并请求，卡片与商店、本地一致。
 * 维护者合并或关闭；提交人可以关闭自己的请求；所有人都能打开 GitLab 查看改动。
 */
export function MergeRequestsView({ filter, searching, maintainer, username, items, onChanged }: MergeRequestsViewProps) {
  const confirm = useConfirm()
  const [pending, setPending] = useState<{ key: string; op: 'merge' | 'close' } | null>(null)
  const visible = filter
    ? items.filter((item) => matchQuery({ displayName: item.title, name: keyOf(item), description: item.author?.username || '' }, filter))
    : items

  async function merge(item: MergeRequestItem) {
    const ok = await confirm({ title: '合并请求', message: `合并 ${keyOf(item)}「${item.title}」？合并后所有人都能更新到这个版本。`, confirmLabel: '合并' })
    if (!ok) return
    setPending({ key: keyOf(item), op: 'merge' })
    try {
      await mergeMergeRequest(item)
      pluginsChanged()
      toast(`已合并 ${keyOf(item)}`, 'success')
      await onChanged()
    } catch (err) { toast(mergeRequestActionFailureText('merge', err), 'error') }
    finally { setPending(null) }
  }

  async function close(item: MergeRequestItem) {
    const ok = await confirm({ title: '关闭合并请求', message: `关闭 ${keyOf(item)}「${item.title}」？`, confirmLabel: '关闭' })
    if (!ok) return
    setPending({ key: keyOf(item), op: 'close' })
    try {
      await closeMergeRequest(item)
      toast(`已关闭 ${keyOf(item)}`, 'success')
      await onChanged()
    } catch (err) { toast(mergeRequestActionFailureText('close', err), 'error') }
    finally { setPending(null) }
  }

  const is = (item: MergeRequestItem, op: 'merge' | 'close') => pending?.key === keyOf(item) && pending.op === op

  if (!visible.length) return <p className="pc-empty">{searching ? '无匹配合并请求' : '暂无合并请求'}</p>
  return (
    <>
      {visible.map((item) => {
        const repo = repoOf(item)
        const mine = item.author?.username === username
        const conflict = item.has_conflicts || item.merge_status === 'cannot_be_merged'
        return (
          <article className="pc-card" key={keyOf(item)}>
            <div className="pc-icon" aria-hidden>{repo.charAt(0).toUpperCase() || '!'}</div>
            <div className="pc-card-body">
              <div className="pc-card-head">
                <h3 className="pc-card-title">{item.title}</h3>
                {conflict ? <span className="pc-badge is-error" title="与 main 冲突，请提交人更新后重新提交">有冲突</span> : null}
                {mine ? <span className="pc-badge">我提交的</span> : null}
              </div>
              <p className="pc-card-meta">
                {[`${repo}!${item.iid}`, item.author?.username ? '提交人 ' + item.author.username : '', timeLabel(item.created_at)].filter(Boolean).join(' · ')}
              </p>
              <p className="pc-card-desc">{item.description?.trim() || `合并到 ${repo} 的 main`}</p>
            </div>
            <div className="pc-card-actions">
              <button type="button" className="pc-btn is-sm is-ghost" onClick={() => void emit('url.open', { url: item.web_url + '/diffs' })}>
                查看改动
              </button>
              {maintainer || mine ? (
                <button type="button" className="pc-btn is-sm is-danger-ghost" disabled={pending !== null} aria-busy={is(item, 'close')} onClick={() => void close(item)}>
                  {is(item, 'close') ? <><span className="pc-spinner" aria-hidden />关闭中…</> : '关闭'}
                </button>
              ) : null}
              {maintainer ? (
                <button
                  type="button"
                  className="pc-btn is-sm is-primary"
                  disabled={pending !== null || conflict}
                  title={conflict ? '与 main 冲突，请提交人更新后重新提交' : undefined}
                  aria-busy={is(item, 'merge')}
                  onClick={() => void merge(item)}
                >
                  {is(item, 'merge') ? <><span className="pc-spinner" aria-hidden />合并中…</> : '合并'}
                </button>
              ) : null}
            </div>
          </article>
        )
      })}
    </>
  )
}
