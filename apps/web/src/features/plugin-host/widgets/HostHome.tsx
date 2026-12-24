import { Codicon } from '@/shared/ui'
import { dutyBrief } from '../autoAIHostAppModel'
import {
  botAvatarOf,
  botIdOf,
  botListTitle,
  botSessionIdOf,
  type BotListItem,
} from '../botListApi'
import { HostBotAvatar } from './HostBotSettingsModal'

/**
 * 主页：每一行就是按钮。点助手打开它，最后一行新建。
 * 还没有工作环境时，点某个助手进入它自己的远控设置。
 */
export function HostHome({
  title,
  bots = [],
  onOpen,
  onCreate,
  onOpenSettings,
}: {
  title: string
  bots?: BotListItem[]
  onOpen?: (sessionId: string) => void
  onCreate?: () => void
  onOpenSettings?: (botId: string) => void
}) {
  return (
    <div className="host-home">
      <h1 className="host-home-title">{title}</h1>
      <ul className="host-home-list">
        {bots.map((item) => {
          const sid = botSessionIdOf(item)
          const id = botIdOf(item)
          const name = botListTitle(item)
          const detail = dutyBrief(item)
          return (
            <li key={id || name}>
              <button
                type="button"
                className="host-home-row"
                disabled={onOpenSettings ? !id || !!item.migrating : !sid || !!item.migrating}
                onClick={() => {
                  if (onOpenSettings) {
                    if (id) onOpenSettings(id)
                    return
                  }
                                    if (sid) onOpen?.(sid)
                }}
              >
                <HostBotAvatar title={name} avatarUrl={botAvatarOf(item)} />
                <span className="host-home-row-copy">
                  <span className="host-home-row-title">{name}</span>
                  {detail ? <span className="host-home-row-duty">{detail}</span> : null}
                </span>
              </button>
            </li>
          )
        })}
        {onCreate ? (
          <li>
            <button type="button" className="host-home-row is-create" onClick={onCreate}>
              <span className="host-bot-rail-add-face" aria-hidden>
                <Codicon name="add" size={18} />
              </span>
              <span className="host-home-row-title">新建助手</span>
            </button>
          </li>
        ) : null}
      </ul>
    </div>
  )
}
