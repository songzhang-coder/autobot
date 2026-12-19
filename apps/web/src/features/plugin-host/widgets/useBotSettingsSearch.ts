/** 助手设置弹窗搜索状态与快捷键 hook（P50-B 从 HostBotSettingsModal 抽出）。 */
import { useEffect, useRef, useState } from 'react'
import {
  isBotSettingsEditableTarget,
  nextBotSettingsSearchQuery,
} from './botSettingsSearchModel'

export function useBotSettingsSearch(open: boolean) {
  const searchRef = useRef<HTMLInputElement | null>(null)
  const queryEmptyRef = useRef(true)
  const [query, setQuery] = useState('')

  useEffect(() => {
    if (!open) {
      setQuery('')
      queryEmptyRef.current = true
    }
  }, [open])

  /** 从空变为有内容时聚焦搜索框，便于接着改字；清空后隐藏。 */
  useEffect(() => {
    if (!open) return
    const empty = !query
    if (queryEmptyRef.current && !empty) searchRef.current?.focus()
    queryEmptyRef.current = empty
  }, [open, query])

  /** 弹窗内直接打字即唤出搜索：焦点不在其它表单控件上时，按键写入搜索框。 */
  useEffect(() => {
    if (!open) return
    const onKey = (ev: globalThis.KeyboardEvent) => {
      if (ev.defaultPrevented || ev.isComposing) return
      if (ev.metaKey || ev.ctrlKey || ev.altKey) return
      const target = ev.target
      if (target === searchRef.current) return
      if (target instanceof HTMLElement && isBotSettingsEditableTarget({
        tagName: target.tagName,
        isContentEditable: target.isContentEditable,
      })) {
        return
      }
      const next = nextBotSettingsSearchQuery(query, ev.key)
      if (next === null) return
      ev.preventDefault()
      if (ev.key === 'Escape') ev.stopPropagation()
      setQuery(next)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [open, query])

  return { query, setQuery, searchRef }
}
