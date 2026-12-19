import { describe, expect, it } from 'bun:test'
import type { BotListItem } from './botListApi'
import {
  botOwnsSession,
  composerLockedReason,
  findAssistantBot,
  findSessionOwnerBot,
  isBotMigratingForSession,
} from './hostSessionOwner'

// P38-B：AutoAIHostApp 里「某会话属于哪个助手 / 是否正在迁移」的判断原本在 4 处重复内联，
// 抽成纯函数后由单测固定语义，避免以后各处漂移。
function bot(
  id: string,
  sessionId: string | undefined,
  tasks: Array<{ id: string; sessionId: string }> = [],
  migrating = false,
): BotListItem {
  return {
    id,
    title: id,
    sessionId,
    migrating,
    tasks: tasks.map((task) => ({
      id: task.id,
      sessionId: task.sessionId,
      title: task.id,
      status: 'running',
      createdAt: '',
      updatedAt: '',
    })) as BotListItem['tasks'],
  }
}

const bots = [
  bot('bot-a', 'sid-a'),
  bot('bot-b', 'sid-b', [{ id: 'task-1', sessionId: 'sid-task' }]),
  bot('bot-c', undefined, [], true),
]

describe('host session owner helpers', () => {
  it('treats both the main session and task sessions as owned', () => {
    expect(botOwnsSession(bots[0], 'sid-a')).toBe(true)
    expect(botOwnsSession(bots[1], 'sid-task')).toBe(true)
    expect(botOwnsSession(bots[1], 'sid-other')).toBe(false)
    expect(botOwnsSession(bots[1], '')).toBe(false)
  })

  it('finds the owner bot including long-task sessions', () => {
    expect(findSessionOwnerBot(bots, 'sid-a')?.id).toBe('bot-a')
    expect(findSessionOwnerBot(bots, 'sid-task')?.id).toBe('bot-b')
    expect(findSessionOwnerBot(bots, 'missing')).toBeNull()
    expect(findSessionOwnerBot(bots, '')).toBeNull()
  })

  it('only matches the assistant main session for composer-level actions', () => {
    expect(findAssistantBot(bots, 'sid-a')?.id).toBe('bot-a')
    expect(findAssistantBot(bots, 'sid-task')).toBeNull()
  })

  it('detects a migrating bot that owns the session', () => {
    expect(isBotMigratingForSession(bots, 'bot-c', 'sid-a')).toBe(false)
    expect(isBotMigratingForSession([bot('bot-d', 'sid-d', [], true)], 'bot-d', 'sid-d')).toBe(true)
    // 迁移中的助手通过长任务 session 命中
    const migratingTask = [bot('bot-e', 'sid-e', [{ id: 't', sessionId: 'sid-e-task' }], true)]
    expect(isBotMigratingForSession(migratingTask, 'bot-e', 'sid-e-task')).toBe(true)
    expect(isBotMigratingForSession(migratingTask, '', 'sid-e-task')).toBe(false)
  })

  it('explains why the composer is locked', () => {
    expect(composerLockedReason(true)).toBe('工作环境迁移中，完成后可继续对话')
    expect(composerLockedReason(false)).toBeUndefined()
  })
})
