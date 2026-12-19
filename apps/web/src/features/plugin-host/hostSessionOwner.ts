import { botIdOf, botSessionIdOf, botTasksOf, type BotListItem } from './botListApi'

/**
 * P38-B：会话归属与迁移判定的纯函数。
 * 宿主里「某会话属于哪个助手 / 是否在工作环境迁移」原先在聊天列与插件页签里重复内联，
 * 抽出来以后语义只有一处，便于单测与会话页签复用。
 */

/** 该助手是否拥有此会话：本尊 sessionId 或任一长任务 sessionId。 */
export function botOwnsSession(row: BotListItem | null | undefined, sessionId: string): boolean {
  const sid = String(sessionId || '').trim()
  if (!row || !sid) return false
  if (botSessionIdOf(row) === sid) return true
  return botTasksOf(row).some((task) => task.sessionId === sid)
}

/** 找会话所属助手（含长任务会话），没有则 null。 */
export function findSessionOwnerBot(
  bots: readonly BotListItem[] | null | undefined,
  sessionId: string,
): BotListItem | null {
  const sid = String(sessionId || '').trim()
  if (!sid) return null
  for (const row of bots || []) {
    if (botOwnsSession(row, sid)) return row
  }
  return null
}

/** 只按助手本尊会话匹配：唤醒词、语音、长任务等 composer 级动作只对本尊开放。 */
export function findAssistantBot(
  bots: readonly BotListItem[] | null | undefined,
  sessionId: string,
): BotListItem | null {
  const sid = String(sessionId || '').trim()
  if (!sid) return null
  for (const row of bots || []) {
    if (botSessionIdOf(row) === sid) return row
  }
  return null
}

/** 指定的 botId 是否正在迁移且拥有该会话（本尊或长任务）。 */
export function isBotMigratingForSession(
  bots: readonly BotListItem[] | null | undefined,
  botId: string,
  sessionId: string,
): boolean {
  const id = String(botId || '').trim()
  if (!id) return false
  for (const row of bots || []) {
    if (botIdOf(row) !== id) continue
    if (!row.migrating) return false
    return botOwnsSession(row, sessionId)
  }
  return false
}

/** composer 锁定时给用户的原因；未迁移时返回 undefined，避免上层写重复文案。 */
export function composerLockedReason(migrating: boolean): string | undefined {
  return migrating ? '工作环境迁移中，完成后可继续对话' : undefined
}
