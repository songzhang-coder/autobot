import { describe, expect, test } from 'bun:test'
import {
  TASK_RUN_LIMIT,
  formatTaskAbsoluteTime,
  formatTaskRelativeTime,
  isTasksPath,
  normalizeTaskStatusFilter,
  taskCountsText,
  taskErrorSummary,
  taskHistoryQuery,
  taskRunKey,
  taskTriggerSummary,
  tasksPathForRun,
  wakeStatusLabel,
  wakeStatusTone,
  wakeTriggerLabel,
} from './taskHistoryModel'

describe('task history model', () => {
  test('maps trigger and status to Chinese labels', () => {
    expect(wakeTriggerLabel('scheduled')).toBe('定时')
    expect(wakeTriggerLabel('event')).toBe('事件')
    expect(wakeTriggerLabel('rerun')).toBe('重跑')
    expect(wakeTriggerLabel('manual')).toBe('手动')
    expect(wakeTriggerLabel('custom')).toBe('custom')
    expect(wakeStatusLabel('running')).toBe('进行中')
    expect(wakeStatusLabel('ok')).toBe('成功')
    expect(wakeStatusLabel('failed')).toBe('失败')
    expect(wakeStatusLabel('cancelled')).toBe('已取消')
    expect(wakeStatusLabel('pending')).toBe('排队中')
    expect(wakeStatusLabel('paused')).toBe('已暂停')
    expect(wakeStatusLabel('weird')).toBe('weird')
    expect(wakeStatusTone('failed')).toBe('error')
    expect(wakeStatusTone('running')).toBe('warn')
    expect(wakeStatusTone('ok')).toBe('ok')
    expect(wakeStatusTone('cancelled')).toBe('muted')
  })

  test('formats relative and absolute times', () => {
    const now = 1_800_000_000
    expect(formatTaskRelativeTime(null, now)).toBe('—')
    expect(formatTaskRelativeTime(0, now)).toBe('—')
    expect(formatTaskRelativeTime(now, now)).toBe('刚刚')
    expect(formatTaskRelativeTime(now - 60, now)).toBe('1 分钟前')
    expect(formatTaskRelativeTime(now - 3600, now)).toBe('1 小时前')
    expect(formatTaskRelativeTime(now - 86400, now)).toBe('1 天前')
    expect(formatTaskAbsoluteTime(null)).toBe('—')
    expect(formatTaskAbsoluteTime(0)).toBe('—')
    expect(formatTaskAbsoluteTime(1_800_000_000)).toBe('2027-01-15 08:00 UTC')
  })

  test('truncates error and trigger summaries', () => {
    expect(taskErrorSummary(null)).toBe('—')
    expect(taskErrorSummary('  上游超时  ')).toBe('上游超时')
    const long = '错'.repeat(120)
    const cut = taskErrorSummary(long, 20)
    expect(cut.length).toBe(21)
    expect(cut.endsWith('…')).toBe(true)
    expect(taskTriggerSummary('')).toBe('—')
    expect(taskTriggerSummary('请总结告警', 3)).toBe('请总结…')
  })

  test('builds counts text and run identity', () => {
    expect(
      taskCountsText({
        botId: 'b1',
        runs: [{ wakeId: 'w1' }],
        queue: [{ queueId: 'q1' }],
        counts: { runs: 1, queue: 1, failed: 1 },
        paused: false,
        pausedAt: null,
      }),
    ).toBe('1 条记录 · 1 个排队 · 1 次失败')
    const run = { wakeId: 'w1', botId: 'b1', status: 'failed' }
    expect(taskRunKey(run as never)).toBe('b1:w1')
    expect(taskRunKey({ wakeId: 'w2' } as never)).toBe('w2')
  })

  test('builds query, path and status filter', () => {
    expect(taskHistoryQuery({ botId: 'b1' })).toBe('botId=b1&limit=' + TASK_RUN_LIMIT)
    expect(taskHistoryQuery({ botId: 'b1', status: 'failed', limit: 20 })).toBe(
      'botId=b1&status=failed&limit=20',
    )
    expect(taskHistoryQuery({ botId: 'b1', limit: 9999 })).toBe('botId=b1&limit=200')
    expect(normalizeTaskStatusFilter('failed')).toBe('failed')
    expect(normalizeTaskStatusFilter('bogus')).toBe('')
    expect(isTasksPath('/tasks')).toBe(true)
    expect(isTasksPath('/tasks/')).toBe(true)
    expect(isTasksPath('/settings/memory')).toBe(false)
    expect(tasksPathForRun()).toBe('/tasks')
    expect(tasksPathForRun('w1')).toBe('/tasks?run=w1')
  })
})
