/**
 * 宿主内置「变更」页签：内联展示长任务会话的增删内容。
 * 观感对齐 git 插件 changes 页（文件卡片 + diff 表）。
 * typeId = builtin:session-changes:<sessionId>
 */

import { useEffect, useState } from 'react'
import { Codicon, DS_ICON_SM } from '@/shared/ui'
import type { HostTabType } from '../hostContentTabs'
import { pinHostChatSession, unpinHostChatSession } from '../hostChatBind'
import {
  fetchSessionCodeChanges,
  type SessionCodeChangeFile,
} from '../sessionCodeChangesApi'
import { sessionChangesErrorText } from '../sessionChangesErrorText'
import { HostMetaTabShell } from './HostMetaTabs'

export const SESSION_CHANGES_TAB_TYPE_ID = 'builtin:session-changes'

export const SESSION_CHANGES_TAB_TYPE: HostTabType = {
  id: SESSION_CHANGES_TAB_TYPE_ID,
  title: '变更',
  icon: 'diff',
}

/** 某会话变更页签的 typeId。 */
export function sessionChangesTypeId(sessionId: string): string {
  const sid = String(sessionId || '').trim()
  return sid ? SESSION_CHANGES_TAB_TYPE_ID + ':' + sid : SESSION_CHANGES_TAB_TYPE_ID
}

/** 从变更页签 typeId 取出会话 id。 */
export function sessionIdFromChangesType(typeId: string): string {
  const id = String(typeId || '').trim()
  const prefix = SESSION_CHANGES_TAB_TYPE_ID + ':'
  return id.startsWith(prefix) ? id.slice(prefix.length).trim() : ''
}

/** 是否为变更页签（含带会话后缀的实例）。 */
export function isSessionChangesTabType(typeId: string): boolean {
  const id = String(typeId || '').trim()
  return id === SESSION_CHANGES_TAB_TYPE_ID || !!sessionIdFromChangesType(id)
}

/** 打开/复用某会话变更页签时用的类型。 */
export function sessionChangesTabType(sessionId: string, title?: string): HostTabType {
  const sid = String(sessionId || '').trim()
  const label = String(title || '').trim()
  return {
    id: sessionChangesTypeId(sid),
    title: label ? `${label} · 变更` : SESSION_CHANGES_TAB_TYPE.title,
    icon: SESSION_CHANGES_TAB_TYPE.icon,
  }
}

type HostSessionChangesPanelProps = {
  sessionId: string
  title?: string
}

type DiffRow = {
  cls: '' | 'add' | 'del' | 'hunk'
  oldNo: string
  newNo: string
  text: string
  sign: string
}

/** 拆文件名与目录（目录用于 RTL 省略）。 */
function splitPath(path: string): { name: string; dir: string } {
  const raw = String(path || '').trim().replace(/\\/g, '/')
  if (!raw) return { name: '', dir: '' }
  const slash = raw.lastIndexOf('/')
  if (slash < 0) return { name: raw, dir: '' }
  return { name: raw.slice(slash + 1) || raw, dir: raw.slice(0, slash) }
}

/** 把 unified diff 解析成表格行（对齐 git 变更插件）。 */
function parseUnifiedDiff(diff: string): DiffRow[] {
  const rows: DiffRow[] = []
  let oldNo = 0
  let newNo = 0
  let inHunk = false
  const text = String(diff || '').replace(/\n$/, '')
  if (!text) return rows
  for (const line of text.split('\n')) {
    if (line.startsWith('@@')) {
      const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$/.exec(line)
      if (m) {
        oldNo = Number(m[1]) || 0
        newNo = Number(m[2]) || 0
      }
      inHunk = true
      rows.push({ cls: 'hunk', oldNo: '', newNo: '', text: line, sign: '' })
      continue
    }
    if (!inHunk) continue
    if (line.startsWith('+')) {
      rows.push({
        cls: 'add',
        oldNo: '',
        newNo: String(newNo++),
        text: line.slice(1),
        sign: '+',
      })
    } else if (line.startsWith('-')) {
      rows.push({
        cls: 'del',
        oldNo: String(oldNo++),
        newNo: '',
        text: line.slice(1),
        sign: '-',
      })
    } else if (line.startsWith('\\')) {
      continue
    } else {
      const body = line.startsWith(' ') ? line.slice(1) : line
      rows.push({
        cls: '',
        oldNo: String(oldNo++),
        newNo: String(newNo++),
        text: body,
        sign: ' ',
      })
    }
  }
  return rows
}

/** 默认展开：短 diff 打开，超长或无正文收起。 */
function defaultOpen(file: SessionCodeChangeFile): boolean {
  if (file.truncated || file.binary) return false
  const lines = String(file.diff || '').split('\n').length
  return lines > 0 && lines <= 400
}

/** 插件列内：本会话文件变更，点击展开增删内容。 */
export function HostSessionChangesPanel({
  sessionId,
  title,
}: HostSessionChangesPanelProps) {
  const sid = String(sessionId || '').trim()
  const [files, setFiles] = useState<SessionCodeChangeFile[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [openMap, setOpenMap] = useState<Record<string, boolean>>({})

  useEffect(() => {
    if (!sid) return
    pinHostChatSession(sid)
    return () => unpinHostChatSession(sid)
  }, [sid])

  useEffect(() => {
    if (!sid) return
    const ac = new AbortController()
    setLoading(true)
    setError(null)
    void fetchSessionCodeChanges(sid, ac.signal)
      .then((review) => {
        setFiles(review.files)
        const next: Record<string, boolean> = {}
        for (const file of review.files) {
          next[file.path] = defaultOpen(file)
        }
        setOpenMap(next)
      })
      .catch((err) => {
        if ((err as { name?: string } | null)?.name === 'AbortError') return
        setError(err)
        setFiles([])
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoading(false)
      })
    return () => ac.abort()
  }, [sid, reloadKey])

  const anyOpen = files.some((file) => openMap[file.path])
  const errorText = error ? sessionChangesErrorText(error) : ''

  if (!sid) return null
  return (
    <HostMetaTabShell
      title={String(title || '').trim() || '变更'}
      icon="diff"
      toolbar={false}
      bodyClassName="is-session-changes"
    >
      <div className="host-session-changes">
        {files.length > 0 ? (
          <div className="host-session-changes-bar">
            <button
              type="button"
              className="host-session-changes-icon-btn"
              title={anyOpen ? '全部收起' : '全部展开'}
              aria-label={anyOpen ? '全部收起' : '全部展开'}
              onClick={() => {
                const next: Record<string, boolean> = {}
                for (const file of files) next[file.path] = !anyOpen
                setOpenMap(next)
              }}
            >
              <Codicon name={anyOpen ? 'chevron-up' : 'chevron-down'} size={DS_ICON_SM} />
            </button>
          </div>
        ) : null}
        {errorText ? (
          <div className="host-inline-error" role="alert">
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
        {loading && !files.length && !errorText ? (
          <div className="host-session-changes-empty">
            <b>加载中…</b>
            正在还原本会话的文件增删内容
          </div>
        ) : errorText ? null : files.length ? (
          <div className="host-session-changes-list">
            {files.map((file) => {
              const expanded = !!openMap[file.path]
              const { name, dir } = splitPath(file.path)
              const tag =
                file.code === 'A' ? '新增' : file.code === 'D' ? '删除' : ''
              const rows = expanded && file.diff ? parseUnifiedDiff(file.diff) : []
              return (
                <section
                  key={file.path}
                  className={
                    'host-session-changes-file' +
                    (expanded ? ' is-open' : '') +
                    (file.code === 'D' ? ' is-deleted' : '')
                  }
                >
                  <button
                    type="button"
                    className="host-session-changes-file-head"
                    title={file.path}
                    aria-expanded={expanded}
                    onClick={() => {
                      setOpenMap((prev) => ({
                        ...prev,
                        [file.path]: !prev[file.path],
                      }))
                    }}
                  >
                    <span className="host-session-changes-chev" aria-hidden>
                      <Codicon name="chevron-down" size={12} />
                    </span>
                    <span className="host-session-changes-file-name">
                      <b>{name}</b>
                      {dir ? <span>{'\u200e' + dir}</span> : null}
                    </span>
                    {tag ? (
                      <span
                        className={
                          'host-session-changes-tag' +
                          (file.code === 'A' ? ' is-add' : ' is-del')
                        }
                      >
                        {tag}
                      </span>
                    ) : null}
                    <span className="host-session-changes-stat">
                      <span className="is-add">+{file.additions}</span>
                      <span className="is-del">−{file.deletions}</span>
                    </span>
                  </button>
                  {expanded ? (
                    file.binary ? (
                      <div className="host-session-changes-note">二进制文件，不显示差异</div>
                    ) : file.truncated ? (
                      <div className="host-session-changes-note">
                        差异过长，不在这里显示全文
                      </div>
                    ) : rows.length ? (
                      <div className="host-session-changes-diff">
                        <table>
                          <tbody>
                            {rows.map((row, idx) => (
                              <tr key={idx} className={row.cls || undefined}>
                                <td className="host-session-changes-ln">{row.oldNo}</td>
                                <td className="host-session-changes-ln">{row.newNo}</td>
                                <td
                                  className="host-session-changes-tx"
                                  data-sign={row.sign}
                                >
                                  {row.text}
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    ) : (
                      <div className="host-session-changes-note">
                        {file.code === 'D'
                          ? '文件已删除（事件里没有可展示的原文）'
                          : '没有可展示的增删内容'}
                      </div>
                    )
                  ) : null}
                </section>
              )
            })}
          </div>
        ) : (
          <div className="host-session-changes-empty">
            <b>没有改动</b>
            这一轮还没有编辑过文件
          </div>
        )}
      </div>
    </HostMetaTabShell>
  )
}
