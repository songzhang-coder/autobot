import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'
import {
  botAvatarOf,
  botDutyOf,
  botListTitle,
  botPaused,
  botSessionIdOf,
  botTasksOf,
  type BotListItem,
} from '../botListApi'
import type { HostTerminalRow } from '../hostTerminalsApi'
import { Codicon } from '@/shared/ui'
import { HostBotAvatar } from './HostBotSettingsModal'
import {
  railCardPlacement,
  railItemDutyBrief,
  railItemStatusLabel,
  railItemWorkspaceLabel,
  type RailCardPlace,
} from './hostBotRailItemModel'

const RAIL_CARD_CLOSE_MS = 160


/** 头像轨：名牌贴着栏边展开，通道盖住栏与名牌之间，指针滑过去不会收起。 */
export function HostBotRailItem({
  item,
  terminal,
  activeSession,
  busy,
  onActivate,
  onTogglePause,
  onSettings,
  onRemove,
}: {
  item: BotListItem
  terminal?: HostTerminalRow
  activeSession: string
  busy: boolean
  onActivate: () => void
  onTogglePause: () => void
  onSettings: () => void
  onRemove: () => void
}) {
  const sid = botSessionIdOf(item)
  const tasks = botTasksOf(item)
  const selected =
    (!!sid && sid === activeSession) ||
    tasks.some((task) => task.sessionId === activeSession)
    const paused = botPaused(item)
  const title = botListTitle(item)
  const dutyBrief = railItemDutyBrief(botDutyOf(item))
  const workspaceLabel = railItemWorkspaceLabel(item, terminal)
  const workspaceOnline = terminal?.online === true
  const statusLabel = railItemStatusLabel(item)


  const triggerRef = useRef<HTMLDivElement | null>(null)
  const cardRef = useRef<HTMLDivElement | null>(null)
  const bridgeRef = useRef<HTMLDivElement | null>(null)
  const closeTimerRef = useRef<number | null>(null)
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<RailCardPlace | null>(null)

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current != null) {
      window.clearTimeout(closeTimerRef.current)
      closeTimerRef.current = null
    }
  }, [])

  const showCard = useCallback(() => {
    clearCloseTimer()
    setOpen(true)
  }, [clearCloseTimer])

  const scheduleHideCard = useCallback(() => {
    clearCloseTimer()
    closeTimerRef.current = window.setTimeout(() => {
      setOpen(false)
      closeTimerRef.current = null
    }, RAIL_CARD_CLOSE_MS)
  }, [clearCloseTimer])

  useEffect(() => () => clearCloseTimer(), [clearCloseTimer])

  useLayoutEffect(() => {
    if (!open) {
      setPos(null)
      return
    }
        const trigger = triggerRef.current?.getBoundingClientRect()
    const card = cardRef.current?.getBoundingClientRect()
    const place = railCardPlacement(trigger ?? null, card ?? null, {
      width: window.innerWidth,
      height: window.innerHeight,
    })
    if (!place) return
    setPos(place)
  }, [open, title, dutyBrief, workspaceLabel, statusLabel])


  useEffect(() => {
    if (!open) return
    const hide = () => setOpen(false)
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') hide()
    }
    const onPointer = (event: PointerEvent) => {
      const node = event.target
      if (!(node instanceof Node)) return
      if (triggerRef.current?.contains(node)) return
      if (cardRef.current?.contains(node)) return
      if (bridgeRef.current?.contains(node)) return
      hide()
    }
    window.addEventListener('scroll', hide, true)
    window.addEventListener('resize', hide)
    window.addEventListener('keydown', onKey)
    window.addEventListener('pointerdown', onPointer)
    return () => {
      window.removeEventListener('scroll', hide, true)
      window.removeEventListener('resize', hide)
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('pointerdown', onPointer)
    }
  }, [open])

  return (
    <div
      ref={triggerRef}
      className={'host-bot-group is-rail-collapsed' + (selected ? ' is-active' : '')}
      onMouseEnter={showCard}
      onMouseLeave={scheduleHideCard}
    >
      <button
        type="button"
        className={
          'host-bot-rail-avatar' +
          (paused ? ' is-paused' : '') +
          (selected ? ' is-active' : '') +
          (item.migrating ? ' is-migrating' : '')
        }
        aria-label={title}
        onClick={onActivate}
      >
        <HostBotAvatar title={title} avatarUrl={botAvatarOf(item)} />
      </button>
      {open && typeof document !== 'undefined'
        ? createPortal(
            <>
            {pos ? (
              <div
                ref={bridgeRef}
                className="host-bot-rail-card-bridge"
                style={{
                  top: pos.bridge.top,
                  left: pos.bridge.left,
                  width: pos.bridge.width,
                  height: pos.bridge.height,
                }}
                onMouseEnter={showCard}
                onMouseLeave={scheduleHideCard}
              />
            ) : null}
            <div
              ref={cardRef}
              className="host-bot-rail-card"
              style={
                pos
                  ? { top: pos.top, left: pos.left }
                  : { top: 0, left: 0, visibility: 'hidden' }
              }
              onMouseEnter={showCard}
              onMouseLeave={scheduleHideCard}
            >
              <button
                type="button"
                className="host-bot-rail-card-main"
                onClick={() => {
                  onActivate()
                  setOpen(false)
                }}
              >
                <HostBotAvatar title={title} avatarUrl={botAvatarOf(item)} size="lg" />
                <span className="host-bot-rail-card-copy">
                  <span className="host-bot-rail-card-title-row">
                    <span className="host-bot-rail-card-title">{title}</span>
                    <span
                      className={
                        'host-bot-env-pill' +
                        (workspaceLabel ? '' : ' is-empty') +
                        (workspaceLabel && workspaceOnline ? ' is-online' : '') +
                        (workspaceLabel && !workspaceOnline ? ' is-offline' : '')
                      }
                    >
                      <span
                        className={
                          'host-bot-env-dot' +
                          (workspaceLabel && workspaceOnline ? ' is-on' : '')
                        }
                        aria-hidden
                      />
                      <span className="host-bot-env-text">
                        {workspaceLabel || '未绑定'}
                      </span>
                    </span>
                  </span>
                  <span className="host-bot-rail-card-meta">
                    {statusLabel
                      ? `${dutyBrief || '助手'} · ${statusLabel}`
                      : dutyBrief || '助手'}
                  </span>
                </span>
              </button>
              <div className="host-bot-rail-card-actions">
                <button
                  type="button"
                  className="host-bot-rail-card-action"
                  disabled={busy}
                  onClick={() => {
                    onTogglePause()
                  }}
                >
                  <Codicon name={paused ? 'play' : 'debug-pause'} size={14} />
                  {paused ? '继续' : '暂停'}
                </button>
                <button
                  type="button"
                  className="host-bot-rail-card-action"
                  onClick={() => {
                    onSettings()
                    setOpen(false)
                  }}
                >
                  <Codicon name="settings-gear" size={14} />
                  设置
                </button>
                <button
                  type="button"
                  className="host-bot-rail-card-action is-danger"
                  disabled={busy}
                  onClick={() => {
                    onRemove()
                    setOpen(false)
                  }}
                >
                  <Codicon name="trash" size={14} />
                  删除
                </button>
              </div>
            </div>
            </>,
            document.body,
          )
        : null}
    </div>
  )
}
