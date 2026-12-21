/**
 * 助手列表与「下次醒来」状态 hook（P49-B 从 AutoAIHostApp 抽出）：
 * 列表加载、删除后清理架子 / 对齐所属 bot、取消唤醒与删除唤醒周期。
 */
import { useCallback, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import { hostActionError } from './hostActionError'
import { botWakeRefreshFailureText } from './widgets/botWakeRefreshFailureText'
import { botIdForSession, botIdOf, fetchBot, updateBot, type BotListItem } from './botListApi'
import {
  adoptBotShelf,
  bindMainChatSession,
  dropBotShelf,
  mainChatSessionId,
  type HostTabLayout,
} from './hostContentTabs'

type ToastLike = { error: (message: string) => void }

export function useHostBotsState(
  setLayout: Dispatch<SetStateAction<HostTabLayout>>,
  persistLayout: (next: HostTabLayout) => void,
  toast: ToastLike,
) {
  const [botsLoading, setBotsLoading] = useState(true)
  const [assistantSessionIds, setAssistantSessionIds] = useState<string[]>([])
  const [bots, setBots] = useState<BotListItem[]>([])
  const [migratingBotId, setMigratingBotId] = useState('')
  const botsRef = useRef(bots)
  botsRef.current = bots
  const [wakeOpen, setWakeOpen] = useState(false)
  const [cancellingWake, setCancellingWake] = useState(false)
  const [deletingCronId, setDeletingCronId] = useState<string | null>(null)

  const onBotsChange = useCallback(
    (state: {
      count: number
      loading: boolean
      sessionIds: string[]
      bots: BotListItem[]
      migratingBotId: string
    }) => {
      setBotsLoading(state.loading)
      setAssistantSessionIds(state.sessionIds)
      setBots(state.bots)
      setMigratingBotId(String(state.migratingBotId || '').trim())
      botsRef.current = state.bots

      // 已删助手清架子；列表就绪后把旧全局页签 / 当前主会话对齐到所属 bot。
      setLayout((prev) => {
        let next = prev
        if (!state.loading) {
          const alive = new Set(
            state.bots.map((row) => botIdOf(row)).filter(Boolean),
          )
          for (const id of Object.keys(next.tabsByBot || {})) {
            if (!alive.has(id)) next = dropBotShelf(next, id)
          }
        }
        const sid = mainChatSessionId(next)
        const botId = botIdForSession(state.bots, sid)
        if (botId) {
          if (!String(next.activeBotId || '').trim()) {
            next = adoptBotShelf(next, botId)
          } else if (String(next.activeBotId || '').trim() !== botId) {
            next = bindMainChatSession(next, sid || String(next.mainSessionId || ''), botId)
          }
        }
        if (next === prev) return prev
        persistLayout(next)
        return next
      })
    },
    [persistLayout, setLayout],
  )

  const onBotUpdated = useCallback((fresh: BotListItem) => {
    const id = botIdOf(fresh)
    if (!id) return
    setBots((prev) => {
      const i = prev.findIndex((row) => botIdOf(row) === id)
      if (i < 0) return prev
      const next = prev.slice()
      next[i] = fresh
      return next
    })
  }, [])

  const onCancelWake = useCallback(
    (bot: BotListItem | null) => {
      if (!bot || cancellingWake) return
      const id = botIdOf(bot)
      if (!id) return
      setCancellingWake(true)
      void updateBot(id, { nextWakeAt: '' })
        .then((fresh) => {
          onBotUpdated(fresh)
          setWakeOpen(false)
        })
        .catch((error) => {
          toast.error(hostActionError('删除唤醒失败', error))
        })
        .finally(() => setCancellingWake(false))
    },
    [cancellingWake, onBotUpdated, toast],
  )

  const onDeleteWakeCron = useCallback(
    (bot: BotListItem | null, cronId: string) => {
      if (!bot || deletingCronId) return
      const id = botIdOf(bot)
      const target = String(cronId || '').trim()
      if (!id || !target) return
      const nextCron = (bot.wakeCron || []).filter((row) => String(row.id || '').trim() !== target)
      setDeletingCronId(target)
      void updateBot(id, { wakeCron: nextCron })
        .then((fresh) => {
          onBotUpdated(fresh)
        })
        .catch((error) => {
          toast.error(hostActionError('删除周期失败', error))
        })
        .finally(() => setDeletingCronId(null))
    },
    [deletingCronId, onBotUpdated, toast],
  )

  /** 展开「下次醒来」时拉最新助手，面板读到的是当前块表。 */
  const onToggleWake = useCallback(
    (bot: BotListItem | null) => {
      const opening = !wakeOpen
      setWakeOpen(opening)
      if (!opening || !bot) return
      const id = botIdOf(bot)
      if (!id) return
      void fetchBot(id)
        .then(onBotUpdated)
        .catch((error) => {
          toast.error(botWakeRefreshFailureText(error))
        })
    },
    [onBotUpdated, toast, wakeOpen],
  )

  return {
    botsLoading,
    assistantSessionIds,
    bots,
    migratingBotId,
    botsRef,
    wakeOpen,
    setWakeOpen,
    cancellingWake,
    deletingCronId,
    onBotsChange,
    onBotUpdated,
    onCancelWake,
    onDeleteWakeCron,
    onToggleWake,
  }
}
