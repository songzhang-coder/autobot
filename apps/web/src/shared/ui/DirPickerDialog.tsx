import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react'
import { Button } from './Button'
import { Codicon } from './Codicon'
import { Modal } from './Modal'
import {
  ROOT_DIR,
  baseName,
  chainOf,
  isValidDirInput,
  joinDir,
  normDir,
  parentDir,
  validFolderName,
} from './dirPath'
import { setDirPickerListener, type DirRequest } from './dirPickerBus'
import { userFacingError } from '../api'

type History = { list: string[]; idx: number }

type TreeRow = { dir: string; name: string; depth: number }

function errorText(err: unknown): string {
  return userFacingError(err)
}

function dirLabel(dir: string): string {
  return dir === ROOT_DIR ? '根目录' : dir
}

/**
 * 挂在应用根：承接 requestDirectory，渲染系统「选择文件夹」风格的对话框。
 */
export function DirPickerHost() {
  const [active, setActive] = useState<DirRequest | null>(null)

  useEffect(() => {
    setDirPickerListener(setActive)
    return () => setDirPickerListener(null)
  }, [])

  if (!active) return null
  return <DirPickerDialog request={active} />
}

function DirPickerDialog({ request }: { request: DirRequest }) {
  const { source } = request
  const initial = useMemo(() => normDir(request.current), [request.current])

  const [cache, setCache] = useState<Record<string, string[]>>({})
  const [errors, setErrors] = useState<Record<string, string>>({})
  const cacheRef = useRef(cache)
  const [cur, setCur] = useState(initial)
  const [picked, setPicked] = useState<string | null>(null)
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set([ROOT_DIR]))
  const [history, setHistory] = useState<History>({ list: [initial], idx: 0 })
  const [editing, setEditing] = useState(false)
  const [pathText, setPathText] = useState('')
  const [pathBad, setPathBad] = useState(false)
  const [creating, setCreating] = useState<string | null>(null)
  const [createErr, setCreateErr] = useState('')
  const [busy, setBusy] = useState(false)
  const bodyRef = useRef<HTMLDivElement | null>(null)
  const treeRef = useRef<HTMLDivElement | null>(null)

  const load = useCallback(
    async (dir: string, force = false): Promise<boolean> => {
      if (!force && cacheRef.current[dir]) return true
      try {
        const names = await source.children(dir)
        cacheRef.current = { ...cacheRef.current, [dir]: names }
        setCache(cacheRef.current)
        setErrors((prev) => {
          if (!(dir in prev)) return prev
          const next = { ...prev }
          delete next[dir]
          return next
        })
        return true
      } catch (err) {
        setErrors((prev) => ({ ...prev, [dir]: errorText(err) }))
        return false
      }
    },
    [source],
  )

  const go = useCallback(
    (dir: string, push = true) => {
      const d = normDir(dir)
      setCur(d)
      setPicked(null)
      setCreating(null)
      setEditing(false)
      setExpanded((prev) => {
        const next = new Set(prev)
        for (const c of chainOf(d)) next.add(c)
        return next
      })
      for (const c of chainOf(d)) void load(c)
      if (push) {
        setHistory((h) => {
          if (h.list[h.idx] === d) return h
          const list = [...h.list.slice(0, h.idx + 1), d]
          return { list, idx: list.length - 1 }
        })
      }
    },
    [load],
  )

  useEffect(() => {
    void load(ROOT_DIR)
    void load(initial).then((ok) => {
      if (ok) go(initial, false)
      else go(ROOT_DIR, false)
    })
    bodyRef.current?.focus()
  }, [initial, load, go])

  const step = useCallback(
    (delta: number) => {
      const idx = history.idx + delta
      if (idx < 0 || idx >= history.list.length) return
      setHistory({ ...history, idx })
      go(history.list[idx], false)
    },
    [go, history],
  )

  const toggle = useCallback(
    (dir: string) => {
      setExpanded((prev) => {
        const next = new Set(prev)
        if (next.has(dir)) next.delete(dir)
        else next.add(dir)
        return next
      })
      void load(dir)
    },
    [load],
  )

  const rows = useMemo(() => {
    const out: TreeRow[] = []
    const walk = (dir: string, depth: number) => {
      out.push({ dir, name: dir === ROOT_DIR ? '根目录' : baseName(dir), depth })
      if (!expanded.has(dir)) return
      for (const n of cache[dir] || []) walk(joinDir(dir, n), depth + 1)
    }
    walk(ROOT_DIR, 0)
    return out
  }, [cache, expanded])

  useEffect(() => {
    const el = treeRef.current?.querySelector<HTMLElement>('.is-current')
    el?.scrollIntoView({ block: 'nearest' })
  }, [cur, rows.length])

  const names = cache[cur]
  const curError = errors[cur]
  const result = picked ?? cur
  const canBack = history.idx > 0
  const canForward = history.idx < history.list.length - 1

  const cancel = () => request.resolve(null)
  const confirm = () => request.resolve(result)

  const startEdit = () => {
    setPathText(cur === ROOT_DIR ? '' : cur)
    setPathBad(false)
    setEditing(true)
  }

  const commitPath = async () => {
    if (!isValidDirInput(pathText)) {
      setPathBad(true)
      return
    }
    const dir = normDir(pathText)
    setBusy(true)
    const ok = await load(dir)
    setBusy(false)
    if (!ok) {
      setPathBad(true)
      return
    }
    go(dir)
  }

  const commitCreate = async () => {
    const name = (creating || '').trim()
    if (!validFolderName(name)) {
      setCreateErr('名称不能为空，且不能含 / 或 \\')
      return
    }
    const dir = joinDir(cur, name)
    setBusy(true)
    try {
      await source.mkdir(dir)
      await load(cur, true)
      setCreating(null)
      setCreateErr('')
      setPicked(dir)
    } catch (err) {
      setCreateErr(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  const onKeyDown = (ev: KeyboardEvent<HTMLDivElement>) => {
    const target = ev.target as HTMLElement
    if (target.tagName === 'INPUT') return
    if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'l') {
      ev.preventDefault()
      startEdit()
      return
    }
    if (ev.altKey && ev.key === 'ArrowLeft') {
      ev.preventDefault()
      step(-1)
      return
    }
    if (ev.altKey && ev.key === 'ArrowRight') {
      ev.preventDefault()
      step(1)
      return
    }
    const list = (names || []).map((n) => joinDir(cur, n))
    if (ev.key === 'ArrowDown' || ev.key === 'ArrowUp') {
      if (!list.length) return
      ev.preventDefault()
      const at = picked ? list.indexOf(picked) : -1
      const next =
        ev.key === 'ArrowDown'
          ? Math.min(list.length - 1, at + 1)
          : at < 0
            ? list.length - 1
            : Math.max(0, at - 1)
      setPicked(list[next])
      return
    }
    if (ev.key === 'Enter') {
      if (target.closest('button')) return
      ev.preventDefault()
      if (picked) go(picked)
      else confirm()
      return
    }
    if (ev.key === 'Backspace' && cur !== ROOT_DIR) {
      ev.preventDefault()
      go(parentDir(cur))
    }
  }

  const crumbs = chainOf(cur)

  return (
    <Modal
      open
      size="lg"
      title={request.title || '选择目录'}
      onClose={cancel}
      closeOnBackdrop
      closeOnEscape={!editing && creating === null}
      className="ds-dir-modal"
      dialogClassName="ds-dir-dialog"
      bodyClassName="ds-dir-body"
      footer={
        <>
          <Button
            variant="ghost"
            className="ds-dir-newfolder"
            disabled={busy || creating !== null || !!curError}
            onClick={() => {
              setCreating('新建文件夹')
              setCreateErr('')
            }}
          >
            <Codicon name="new-folder" size={14} /> 新建文件夹
          </Button>
          <span className="ds-dir-picked" title={dirLabel(result)}>
            已选：{dirLabel(result)}
          </span>
          <Button variant="ghost" onClick={cancel}>
            取消
          </Button>
          <Button variant="primary" onClick={confirm} disabled={!!curError && !picked}>
            选择
          </Button>
        </>
      }
    >
      <div className="ds-dir" ref={bodyRef} tabIndex={-1} onKeyDown={onKeyDown}>
        <div className="ds-dir-toolbar">
          <button
            type="button"
            className="ds-dir-nav"
            title="后退 (Alt+←)"
            aria-label="后退"
            disabled={!canBack}
            onClick={() => step(-1)}
          >
            <Codicon name="arrow-left" size={14} />
          </button>
          <button
            type="button"
            className="ds-dir-nav"
            title="前进 (Alt+→)"
            aria-label="前进"
            disabled={!canForward}
            onClick={() => step(1)}
          >
            <Codicon name="arrow-right" size={14} />
          </button>
          <button
            type="button"
            className="ds-dir-nav"
            title="上一级 (Backspace)"
            aria-label="上一级"
            disabled={cur === ROOT_DIR}
            onClick={() => go(parentDir(cur))}
          >
            <Codicon name="arrow-up" size={14} />
          </button>
          {editing ? (
            <input
              className={'ds-dir-pathinput' + (pathBad ? ' is-bad' : '')}
              autoFocus
              spellCheck={false}
              value={pathText}
              placeholder="输入目录路径，如 apps/server，回车跳转"
              title={pathBad ? '目录不存在' : undefined}
              onChange={(e) => {
                setPathText(e.target.value)
                setPathBad(false)
              }}
              onFocus={(e) => e.currentTarget.select()}
              onBlur={() => setEditing(false)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void commitPath()
                } else if (e.key === 'Escape') {
                  e.preventDefault()
                  e.stopPropagation()
                  setEditing(false)
                  bodyRef.current?.focus()
                }
              }}
            />
          ) : (
            <div
              className="ds-dir-crumbs"
              title="点击空白处输入路径 (Ctrl/Cmd+L)"
              onClick={startEdit}
            >
              {crumbs.map((dir, i) => (
                <span key={dir} className="ds-dir-crumb-wrap">
                  {i > 0 ? <Codicon name="chevron-right" size={12} className="ds-dir-sep" /> : null}
                  <button
                    type="button"
                    className={'ds-dir-crumb' + (dir === cur ? ' is-last' : '')}
                    onClick={(e) => {
                      e.stopPropagation()
                      go(dir)
                    }}
                  >
                    {dir === ROOT_DIR ? '根目录' : baseName(dir)}
                  </button>
                </span>
              ))}
            </div>
          )}
          <button
            type="button"
            className="ds-dir-nav"
            title="刷新"
            aria-label="刷新"
            onClick={() => void load(cur, true)}
          >
            <Codicon name="refresh" size={14} />
          </button>
        </div>

        <div className="ds-dir-main">
          <div className="ds-dir-tree" ref={treeRef} role="tree" aria-label="目录树">
            {rows.map((row) => {
              const open = expanded.has(row.dir)
              const kids = cache[row.dir]
              const leaf = kids !== undefined && kids.length === 0
              return (
                <div
                  key={row.dir}
                  role="treeitem"
                  aria-expanded={leaf ? undefined : open}
                  aria-selected={row.dir === cur}
                  className={'ds-dir-trow' + (row.dir === cur ? ' is-current' : '')}
                  style={{ paddingLeft: 6 + row.depth * 14 }}
                  title={dirLabel(row.dir)}
                  onClick={() => go(row.dir)}
                >
                  <span
                    className={'ds-dir-twist' + (leaf ? ' is-leaf' : '')}
                    onClick={(e) => {
                      e.stopPropagation()
                      if (!leaf) toggle(row.dir)
                    }}
                  >
                    <Codicon name={open ? 'chevron-down' : 'chevron-right'} size={12} />
                  </span>
                  <Codicon name={open ? 'folder-opened' : 'folder'} size={14} className="ds-dir-icon" />
                  <span className="ds-dir-tname">{row.name}</span>
                </div>
              )
            })}
          </div>

          <div className="ds-dir-list" role="listbox" aria-label="子目录">
            <div className="ds-dir-listhead">名称</div>
            {creating !== null ? (
              <div className="ds-dir-row is-creating">
                <Codicon name="folder" size={14} className="ds-dir-icon" />
                <input
                  className={'ds-dir-newinput' + (createErr ? ' is-bad' : '')}
                  autoFocus
                  spellCheck={false}
                  value={creating}
                  disabled={busy}
                  onChange={(e) => {
                    setCreating(e.target.value)
                    setCreateErr('')
                  }}
                  onFocus={(e) => e.currentTarget.select()}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault()
                      void commitCreate()
                    } else if (e.key === 'Escape') {
                      e.preventDefault()
                      e.stopPropagation()
                      setCreating(null)
                      setCreateErr('')
                      bodyRef.current?.focus()
                    }
                  }}
                />
                {createErr ? <span className="ds-dir-err">{createErr}</span> : null}
              </div>
            ) : null}
            {names === undefined && !curError ? (
              <div className="ds-dir-empty">加载中…</div>
            ) : null}
            {curError ? (
              <div className="ds-dir-empty is-error">
                无法读取目录：{curError}
                <button type="button" className="ds-dir-retry" onClick={() => void load(cur, true)}>
                  重试
                </button>
              </div>
            ) : null}
            {names && !names.length && creating === null ? (
              <div className="ds-dir-empty">此目录下没有子目录</div>
            ) : null}
            {(names || []).map((n) => {
              const dir = joinDir(cur, n)
              return (
                <div
                  key={dir}
                  role="option"
                  aria-selected={picked === dir}
                  className={'ds-dir-row' + (picked === dir ? ' is-picked' : '')}
                  onClick={() => setPicked(dir)}
                  onDoubleClick={() => go(dir)}
                >
                  <Codicon name="folder" size={14} className="ds-dir-icon" />
                  <span className="ds-dir-rname">{n}</span>
                </div>
              )
            })}
          </div>
        </div>
      </div>
    </Modal>
  )
}
