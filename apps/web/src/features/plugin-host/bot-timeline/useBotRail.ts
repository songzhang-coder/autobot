import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchBotRailPage } from './botRailApi'
import { botRailOlderErrorText } from './botRailOlderErrorText'
import {
  entriesFromBotRail,
  mergeSilentRailPage,
  type BotTimelineEntry,
} from './projectBotEntries'

/** 岗位轨：首屏 / 上翻 / 静默同步。loading 只在换会话。 */
export function useBotRail(sessionId: string): {
  entries: BotTimelineEntry[]
  loading: boolean
  error: string
  olderError: string
  hasMore: boolean
  loadOlder: () => Promise<boolean>
  /** 后台拉最新一页合并定稿；不改动上翻游标。 */
  syncSilent: () => Promise<void>
} {
  const sid = sessionId.trim()
  const [entries, setEntries] = useState<BotTimelineEntry[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [olderError, setOlderError] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [nextBefore, setNextBefore] = useState('')
  const loadingOlder = useRef(false)
  const gen = useRef(0)

  useEffect(() => {
    if (!sid) {
      setEntries([])
      setLoading(false)
      setError('')
      setOlderError('')
      setHasMore(false)
      setNextBefore('')
      return
    }
    const my = ++gen.current
    const abort = new AbortController()
    setLoading(true)
    setError('')
    setOlderError('')
    void fetchBotRailPage({ sessionId: sid, signal: abort.signal })
      .then((page) => {
        if (my !== gen.current) return
        setEntries(entriesFromBotRail(page.entries))
        setHasMore(page.hasMore)
        setNextBefore(page.nextBefore)
        setLoading(false)
      })
      .catch((err) => {
        if (abort.signal.aborted || my !== gen.current) return
        setError(err instanceof Error ? err.message : String(err))
        setEntries([])
        setLoading(false)
      })
    return () => abort.abort()
  }, [sid])

  const syncSilent = useCallback(async () => {
    if (!sid) return
    const my = gen.current
    try {
      const page = await fetchBotRailPage({ sessionId: sid })
      if (my !== gen.current) return
      setEntries((prev) => mergeSilentRailPage(prev, entriesFromBotRail(page.entries)))
      // 最新一页的 nextBefore/hasMore 只描述「最新窗」；写回会把已上翻进度打回开头，
      // 之后 loadOlder 又从头一页页翻、去重后像空转。上翻游标只由首屏与 loadOlder 维护。
      setError('')
    } catch {
      /* 定稿已在列表里；游标稍后再点开详情也可拉 */
    }
  }, [sid])

  const loadOlder = useCallback(async (): Promise<boolean> => {
    if (!sid || !hasMore || !nextBefore || loadingOlder.current || loading) return false
    loadingOlder.current = true
    const my = gen.current
    setOlderError('')
    try {
      const page = await fetchBotRailPage({ sessionId: sid, before: nextBefore })
      if (my !== gen.current) return false
      if (!page.entries.length) {
        setHasMore(false)
        setNextBefore('')
        return false
      }
      const older = entriesFromBotRail(page.entries)
      setEntries((prev) => {
        const seen = new Set(prev.map((row) => row.id))
        const fromSeen = new Set(prev.map((row) => String(row.from || '').trim()).filter(Boolean))
        return [
          ...older.filter((row) => {
            if (row.id && seen.has(row.id)) return false
            const from = String(row.from || '').trim()
            if (from && fromSeen.has(from)) return false
            return true
          }),
          ...prev,
        ]
      })
      setHasMore(page.hasMore)
      setNextBefore(page.nextBefore)
      return true
    } catch (err) {
      if (my === gen.current) setOlderError(botRailOlderErrorText(err))
      return false
    } finally {
      loadingOlder.current = false
    }
  }, [sid, hasMore, nextBefore, loading])

  return { entries, loading, error, olderError, hasMore, loadOlder, syncSilent }
}
