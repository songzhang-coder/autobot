import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'bun:test'
import type { BotListItem } from './botListApi'
import { buildComposerMetaState } from './hostComposerAreaModel'

// P39-C：AutoAIHostApp 里 composer 区域的归属/长任务/唤醒/迁移判定内联在 JSX 闭包里，
// 抽到纯函数 + 组件后由单测固定语义，并确保宿主继续委托给 HostComposerArea。
function bot(
  id: string,
  sessionId: string | undefined,
  tasks: Array<{ id: string; sessionId: string }> = [],
  migrating = false,
  wakeText = '',
): BotListItem {
  return {
    id,
    title: id,
    sessionId,
    migrating,
    wakeText,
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
  bot('bot-a', 'sid-a', [], false, '巡检IM'),
  bot('bot-b', 'sid-b', [{ id: 'task-1', sessionId: 'sid-task' }]),
  bot('bot-c', 'sid-c', [], true),
]

describe('host composer meta model', () => {
  it('resolves owner, active bot, tasks and wake parts for an assistant session', () => {
    const state = buildComposerMetaState(bots, ['sid-a'], '', 'sid-a')
    expect(state.ownerBot?.id).toBe('bot-a')
    expect(state.activeBot?.id).toBe('bot-a')
    expect(state.ownerTasks).toEqual([])
    expect(state.wakeParts?.text).toBe('巡检IM')
    expect(state.migratingLocked).toBe(false)
  })

  it('keeps owner/long-task lookup but assistant-only actions stay empty for task sessions', () => {
    const state = buildComposerMetaState(bots, ['sid-b'], '', 'sid-task')
    expect(state.ownerBot?.id).toBe('bot-b')
    expect(state.activeBot).toBeNull()
    expect(state.ownerTasks.length).toBe(1)
    expect(state.wakeParts).toBeNull()
  })

  it('flags the composer lock only when the owning bot is migrating', () => {
    const state = buildComposerMetaState(bots, ['sid-c'], 'bot-c', 'sid-c')
    expect(state.migratingLocked).toBe(true)
    expect(buildComposerMetaState([], [], '', 'missing')).toEqual({
      ownerBot: null,
      activeBot: null,
      ownerTasks: [],
      wakeParts: null,
      migratingLocked: false,
    })
  })
})

describe('host composer area extraction', () => {
  it('AutoAIHostApp delegates the composer area to HostComposerArea', () => {
    const app = readFileSync(join(import.meta.dir, 'AutoAIHostApp.tsx'), 'utf8')
    expect(app).toContain('<HostComposerArea')
    expect(app).not.toContain('<HostWakePanel')
    expect(app).not.toContain('HostWakeRingButton')
    const area = readFileSync(join(import.meta.dir, 'HostComposerArea.tsx'), 'utf8')
    expect(area).toContain('export function HostComposerArea')
  })
})
