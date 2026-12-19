import {
  botSessionIdOf,
  botTasksOf,
  formatBotWakeParts,
  type BotListItem,
  type BotTask,
} from './botListApi'
import { findSessionOwnerBot, isBotMigratingForSession } from './hostSessionOwner'

/**
 * P39-C：composer 区域的派生状态（归属助手 / 当前助手本尊 / 长任务 / 唤醒 / 迁移锁）。
 * 从 AutoAIHostApp 的内联闭包抽出，HostComposerArea 与单测共用。
 */
export type ComposerMetaState = {
  ownerBot: BotListItem | null
  activeBot: BotListItem | null
  ownerTasks: BotTask[]
  wakeParts: ReturnType<typeof formatBotWakeParts>
  migratingLocked: boolean
}

export function buildComposerMetaState(
  bots: BotListItem[],
  assistantSessionIds: string[],
  migratingBotId: string,
  sid: string,
): ComposerMetaState {
  const ownerBot = findSessionOwnerBot(bots, sid)
  const activeBot = assistantSessionIds.includes(sid)
    ? bots.find((row) => botSessionIdOf(row) === sid) || null
    : null
  return {
    ownerBot,
    activeBot,
    ownerTasks: botTasksOf(ownerBot),
    wakeParts: formatBotWakeParts(activeBot),
    migratingLocked: isBotMigratingForSession(bots, migratingBotId, sid),
  }
}
