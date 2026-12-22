/** 助手左栏列表体（P52-B 从 HostBotList 抽出）：助手行 + 新建按钮。 */
import { Codicon, Tooltip } from '@/shared/ui'
import type { BotListItem } from '../botListApi'
import { botIdOf, botWorkspaceDeviceOf } from '../botListApi'
import type { HostTerminalRow } from '../hostTerminalsApi'
import { HostBotRailItem } from './HostBotRailItem'
import { shouldShowBotList } from './hostBotListModel'

export type HostBotListBodyProps = {
  loggedIn: boolean
  user: string
  loading: boolean
  bots: BotListItem[]
  terminalsById: Record<string, HostTerminalRow>
  activeSession: string
  busyId: string
  onActivate: (item: BotListItem) => void
  onTogglePause: (item: BotListItem) => void
  onSettings: (item: BotListItem) => void
    onRemove: (item: BotListItem) => void
  onCreate: () => void
  /** 打开「从模板开始」弹窗。 */
  onCreateFromTemplate: () => void
}

export function HostBotListBody({
  loggedIn,
  user,
  loading,
  bots,
  terminalsById,
  activeSession,
  busyId,
  onActivate,
  onTogglePause,
  onSettings,
    onRemove,
  onCreate,
  onCreateFromTemplate,
}: HostBotListBodyProps) {
  const visible = shouldShowBotList(loggedIn, user, loading, bots.length)
  return (
    <div className="host-list-body host-bot-list-body is-rail-collapsed">
      {visible ? (
        <>
          {bots.map((item) => {
            const id = botIdOf(item)
            return (
              <HostBotRailItem
                key={id}
                item={item}
                terminal={terminalsById[botWorkspaceDeviceOf(item)]}
                activeSession={activeSession}
                busy={busyId === id}
                onActivate={() => onActivate(item)}
                onTogglePause={() => onTogglePause(item)}
                onSettings={() => onSettings(item)}
                onRemove={() => onRemove(item)}
              />
            )
          })}
                    <Tooltip content="从模板开始" placement="right">
            <button
              type="button"
              className="host-bot-rail-avatar host-bot-rail-template"
              id="btnHostBotFromTemplate"
              aria-label="从模板开始"
              onClick={onCreateFromTemplate}
            >
              <span className="host-bot-rail-add-face" aria-hidden>
                <Codicon name="tasklist" size={16} />
              </span>
            </button>
          </Tooltip>
          <Tooltip content="新建助手" placement="right">
            <button
              type="button"
              className="host-bot-rail-avatar host-bot-rail-add"
              id="btnHostBotAdd"
              aria-label="新建助手"
              onClick={onCreate}
            >
              <span className="host-bot-rail-add-face" aria-hidden>
                <Codicon name="add" size={18} />
              </span>
            </button>
          </Tooltip>
        </>
      ) : null}
    </div>
  )
}
