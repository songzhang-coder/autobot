import { useEffect, useMemo, useState } from 'react'
import { fetchTerminalCalls, submitMergeRequest, type BotScope, type PluginRow, type TerminalCall } from './api'
import { useConfirm } from './ConfirmDialog'
import { emit, toast } from './plugin-sdk'
import { PluginCard } from './PluginCard'
import { matchQuery, type PluginAction } from './pluginRules'
import { mergeRequestFailureText } from './pluginFailureText'
import { terminalCallFailureText } from './terminalCallFailureText'

/** 终端级事件与状态的中文标签；未知事件名原样显示。 */
const TERMINAL_EVENT_LABEL: Record<string, string> = {
  'terminal.ready': '终端上线',
  'plugin.settings.changed': '设置变更',
}
const TERMINAL_STATUS_LABEL: Record<TerminalCall['status'], string> = {
  running: '执行中',
  done: '完成',
  error: '失败',
}

/** 卡片里按终端列出最近一次终端级调用；没有调用时不占位。 */
function TerminalCallRows({ calls }: { calls: TerminalCall[] }) {
  if (!calls.length) return null
  return (
    <div className="pc-terminal-calls">
      {calls.slice(0, 6).map((call) => {
        // P87-A：终端调用失败给中文原因与下一步，而不是把服务端原文直接怼进详情列。
        const detail = call.error ? terminalCallFailureText(call.error) : terminalResultText(call.result)
        const at = new Date(call.startedAt)
        return (
          <div className="pc-terminal-row" key={`${call.terminal}:${call.event}`}>
            <span className="pc-terminal-time">{Number.isNaN(at.getTime()) ? call.startedAt : at.toLocaleTimeString()}</span>
            <span className="pc-terminal-event">{TERMINAL_EVENT_LABEL[call.event] || call.event}</span>
            <span className="pc-terminal-id" title={call.terminal}>{call.terminal}</span>
            <span className={'pc-terminal-status is-' + call.status}>{TERMINAL_STATUS_LABEL[call.status]}</span>
            {detail ? (
              <span className={'pc-terminal-detail' + (call.error ? ' is-error' : '')} title={detail}>{detail}</span>
            ) : null}
          </div>
        )
      })}
    </div>
  )
}

/** 动作 result 的一行摘要；结果为空时不占位。 */
function terminalResultText(result: unknown): string {
  if (!result || typeof result !== 'object' || !Object.keys(result as Record<string, unknown>).length) return ''
  try {
    return JSON.stringify(result)
  } catch {
    return ''
  }
}

type MyPluginsViewProps = {
  scope: BotScope
  query: string
  /** 本地插件目录（含 git 状态）。 */
  rows: PluginRow[]
  /** 已装列表已经返回；未返回前不显示空态。 */
  ready: boolean
  busyId: string
  /** 有设置项的插件名，卡片据此显示「设置」入口。 */
  configurable: Set<string>
  onAction: (action: PluginAction, row: PluginRow) => void
  onOpen: (plugin: string) => void
  /** 提交合并请求后刷新。 */
  onChanged: () => Promise<void>
}

/**
 * 「本地」：autoai-plugins/ 下的插件目录，每个都是 GitLab 仓库的克隆，Agent 从这里加载。
 * 编辑即改目录里的文件；有改动时提交合并请求（git commit + push）；main 有新提交时更新（git pull）；删除即删目录。
 */
export function MyPluginsView({ scope, query, rows, ready, busyId, configurable, onAction, onOpen, onChanged }: MyPluginsViewProps) {
  const confirm = useConfirm()
  const [submitting, setSubmitting] = useState('')

  const visibleRows = useMemo(() => rows.filter((row) => matchQuery(row, query)), [rows, query])
  const [terminalCalls, setTerminalCalls] = useState<Record<string, TerminalCall[]>>({})

  // 「本地」页签每 5 秒刷新一次按终端投递的调用记录；动作在跑时状态从 running 变 done/error。
  useEffect(() => {
    let cancelled = false
    const load = async () => {
      const entries = await Promise.all(visibleRows.map(async (row) => {
        try {
          return [row.name, await fetchTerminalCalls(row.name, scope)] as const
        } catch {
          return [row.name, [] as TerminalCall[]] as const
        }
      }))
      if (!cancelled) setTerminalCalls(Object.fromEntries(entries))
    }
    void load()
    const timer = setInterval(() => void load(), 5000)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
  }, [scope, visibleRows])

  async function mergeRequest(row: PluginRow) {
    const title = `${row.name}: 更新`
    const ok = await confirm({
      title: '提交合并请求',
      message: `提交 autoai-plugins/${row.name}/ 的改动（git commit + push），GitLab 上会建一个指向 main 的合并请求，维护者合并后所有人都能更新。`,
      confirmLabel: '提交',
    })
    if (!ok) return
    setSubmitting(row.name)
    try {
      const url = await submitMergeRequest(row.name, title, scope)
      toast(url ? `已提交合并请求：${url}` : '已推送，合并请求已创建', 'success')
      await onChanged()
    } catch (err) { toast(mergeRequestFailureText(err), 'error') }
    finally { setSubmitting('') }
  }

  return (
    <section className="pc-mine">
      {ready && !visibleRows.length ? (
        <p className="pc-empty">{rows.length ? '无匹配插件' : '还没有插件，可从商店安装'}</p>
      ) : null}
      {visibleRows.map((row) => (
        <PluginCard
          key={row.id}
          row={row}
          tab="installed"
          busy={busyId === row.id || submitting === row.name}
          configurable={configurable.has(row.name)}
          onAction={(action) => onAction(action, row)}
          onOpen={() => onOpen(row.name)}
          footer={<TerminalCallRows calls={terminalCalls[row.name] || []} />}
        >
          <button type="button" className="pc-btn is-sm" onClick={() => void emit('folder.open', { dir: `autoai-plugins/${row.name}` })}>
            编辑
          </button>
          {row.dirty ? (
            <button
              type="button"
              className="pc-btn is-sm is-primary"
              disabled={submitting !== ''}
              aria-busy={submitting === row.name}
              onClick={() => void mergeRequest(row)}
            >
              {submitting === row.name ? <><span className="pc-spinner" aria-hidden />提交中…</> : '提交合并请求'}
            </button>
          ) : null}
        </PluginCard>
      ))}
    </section>
  )
}
