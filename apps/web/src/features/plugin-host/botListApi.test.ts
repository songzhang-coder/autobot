import { describe, expect, it } from 'bun:test'
import {
  botIdForSession,
  botLlmSlotOf,
  botSubtaskLlmSlotsOf,
  botTasksOf,
  formatBotTaskState,
  formatBotWakeParts,
  formatDurationMs,
  formatWakeAt,
  orderLongTasks,
} from './botListApi'

describe('botIdForSession', () => {
  it('matches the assistant session or a long-task session', () => {
    const bots = [
      {
        id: 'bot-a',
        title: 'A',
        sessionId: 'sess-a',
        tasks: [{ sessionId: 'task-a', title: '长任务', running: true }],
      },
      { id: 'bot-b', title: 'B', sessionId: 'sess-b' },
    ]
    expect(botIdForSession(bots, 'sess-b')).toBe('bot-b')
    expect(botIdForSession(bots, 'task-a')).toBe('bot-a')
    expect(botIdForSession(bots, 'missing')).toBe('')
  })
})

describe('botTasksOf', () => {
  it('keeps tasks with a sessionId', () => {
    expect(
      botTasksOf({
        id: 'b1',
        title: '助手',
        tasks: [{ sessionId: 'work-1', title: '修告警', running: true }, { sessionId: '', title: 'skip' }],
      }),
    ).toEqual([
      {
        sessionId: 'work-1',
        title: '修告警',
        status: '',
        createdAt: '',
        updatedAt: '',
        startedAt: '',
        endedAt: '',
        durationMs: 0,
        totalTokens: 0,
        additions: 0,
        deletions: 0,
        changedFiles: 0,
        running: true,
      },
    ])
  })

  it('reads stored duration, tokens, and line changes', () => {
    expect(
      botTasksOf({
        id: 'b1',
        title: '助手',
        tasks: [
          {
            sessionId: 'work-1',
            title: '修告警',
            durationMs: 65000,
            totalTokens: 1500,
            additions: 12,
            deletions: 3,
            changedFiles: 2,
          },
        ],
      })[0],
    ).toMatchObject({
      durationMs: 65000,
      totalTokens: 1500,
      additions: 12,
      deletions: 3,
      changedFiles: 2,
    })
  })

  it('treats missing tasks as empty', () => {
    expect(botTasksOf({ id: 'b1', title: '助手' })).toEqual([])
    expect(botTasksOf(null)).toEqual([])
  })
})

describe('orderLongTasks', () => {
  it('pins running tasks above finished ones and keeps each group order', () => {
    const tasks = [
      { sessionId: 'new-done', title: '新完成', running: false },
      { sessionId: 'old-run', title: '早先还在跑', running: true },
      { sessionId: 'mid-fail', title: '失败', running: false },
      { sessionId: 'newer-run', title: '后开的进行中', running: true },
    ]
    expect(orderLongTasks(tasks).map((task) => task.sessionId)).toEqual([
      'old-run',
      'newer-run',
      'new-done',
      'mid-fail',
    ])
  })

  it('returns the same list when every task is in one group', () => {
    const idle = [
      { sessionId: 'a', title: 'a' },
      { sessionId: 'b', title: 'b' },
    ]
    expect(orderLongTasks(idle)).toBe(idle)
    const live = [
      { sessionId: 'a', title: 'a', running: true },
      { sessionId: 'b', title: 'b', running: true },
    ]
    expect(orderLongTasks(live)).toBe(live)
  })
})

describe('formatDurationMs', () => {
  it('formats stored milliseconds', () => {
    expect(formatDurationMs(0)).toBe('0s')
    expect(formatDurationMs(45000)).toBe('45s')
    expect(formatDurationMs(65000)).toBe('1m 5s')
    expect(formatDurationMs(3_900_000)).toBe('1h 05m')
  })
})

describe('formatWakeAt', () => {
  it('formats a time from ISO', () => {
    const got = formatWakeAt('2026-10-20T09:37:23Z')
    expect(got).toMatch(/\d{1,4}\/\d{1,2} \d{2}:\d{2}/)
  })

  it('keeps empty and invalid input as-is', () => {
    expect(formatWakeAt('')).toBe('')
    expect(formatWakeAt('not-a-time')).toBe('not-a-time')
  })
})

describe('formatBotWakeParts', () => {
  // 相对当前时间的未来时刻：写死绝对时间会在该时刻过后变成「已过期」，测试随即变红（时间炸弹）。
  const futureIso = (minutesAhead = 45) => new Date(Date.now() + minutesAhead * 60_000).toISOString()

  it('shows the scheduled wake text and time', () => {
    const parts = formatBotWakeParts({
      id: 'b1',
      title: '助手',
            nextWakeAt: futureIso(),
      wakeText: '巡检IM',
    })
    expect(parts?.text).toBe('巡检IM')
    expect(parts?.when).toMatch(/\d{2}:\d{2}/)
  })

  it('puts the wake time on the tail', () => {
    const parts = formatBotWakeParts({
      id: 'b1',
      title: '助手',
            nextWakeAt: futureIso(),
      wakeText: '巡检IM',
    })
    expect(parts?.text).toBe('巡检IM')
    expect(parts?.when).toMatch(/\d{2}:\d{2}/)
  })

  it('keeps the tail when only the next piece of work is written', () => {
    const parts = formatBotWakeParts({ id: 'b1', title: '助手', wakeText: '巡检IM' })
    expect(parts?.when).toBe('')
    expect(parts?.text).toBe('巡检IM')
    expect(parts?.blocks).toEqual([{ key: 'assistant', label: '助手', text: '巡检IM' }])
  })

  it('hides a due time that has already passed', () => {
    const parts = formatBotWakeParts({
      id: 'b1',
      title: '助手',
      nextWakeAt: '2020-01-01T00:00:00Z',
      wakeText: 'wake',
    })
    expect(parts?.when).toBe('')
    expect(parts?.text).toBe('wake')
  })

  it('lists each wake block for the expand panel', () => {
    const parts = formatBotWakeParts({
      id: 'b1',
      title: '助手',
            nextWakeAt: futureIso(),
      wakeText: '早报\n飞书提醒',
      wakeBlocks: { assistant: '早报', feishu: '飞书提醒' },
    })
    expect(parts?.blocks).toEqual([
      { key: 'assistant', label: '助手', text: '早报' },
      { key: 'feishu', label: 'feishu', text: '飞书提醒' },
    ])
  })
})

describe('formatBotTaskState', () => {
  // 用本地时间构造 ISO 字符串，断言不依赖运行机器的时区；年份取当前年，避免跨年后多出 "YYYY/" 前缀。
  const localIso = (month: number, day: number, hour: number, minute: number) =>
    new Date(new Date().getFullYear(), month - 1, day, hour, minute, 0).toISOString()

  it('writes 进行中 for a running task', () => {
    expect(formatBotTaskState({ sessionId: 's', title: 't', running: true })).toBe('进行中')
  })

  it('writes 正在停止 while stopping', () => {
    expect(formatBotTaskState({ sessionId: 's', title: 't', running: true }, { stopping: true })).toBe('正在停止')
  })

  it('marks failed tasks', () => {
    expect(
      formatBotTaskState({ sessionId: 's', title: 't', status: 'failed', createdAt: localIso(10, 23, 8, 52) }),
    ).toBe('失败 · 10/23 08:52 创建')
  })

  // 更新时间会被唤醒与后续回复推后，显示与排序都只看创建时间。
  it('shows the creation time, not the update time', () => {
    expect(
      formatBotTaskState({
        sessionId: 's',
        title: 't',
        status: 'idle',
        createdAt: localIso(10, 1, 8, 52),
        updatedAt: localIso(10, 29, 11, 0),
      }),
    ).toBe('已结束 · 10/1 08:52 创建')
  })

  it('falls back to 已结束 when the task carries no creation time', () => {
    expect(formatBotTaskState({ sessionId: 's', title: 't' })).toBe('已结束')
  })
})

describe('llm slot fields', () => {
  it('reads llmSlot and dedupes subtaskLlmSlots', () => {
    expect(botLlmSlotOf({ id: 'b', title: '助手', llmSlot: ' llm/main ' })).toBe('llm/main')
    expect(botLlmSlotOf({ id: 'b', title: '助手' })).toBe('')
    expect(
      botSubtaskLlmSlotsOf({
        id: 'b',
        title: '助手',
        subtaskLlmSlots: [' llm/a ', '', 'llm/a', 'llm/b'],
      }),
    ).toEqual(['llm/a', 'llm/b'])
    expect(botSubtaskLlmSlotsOf({ id: 'b', title: '助手' })).toEqual([])
  })
})
