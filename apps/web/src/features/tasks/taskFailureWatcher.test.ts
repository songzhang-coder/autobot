import { describe, expect, test } from 'bun:test'
import {
  loadSeenFailureRuns,
  markSeenFailureRuns,
  pickNewFailures,
  taskFailureMessage,
  taskFailureNotice,
} from './taskFailureWatcher'

function memoryStorage(): Storage {
  const map = new Map<string, string>()
  return {
    get length() {
      return map.size
    },
    clear: () => map.clear(),
    getItem: (key: string) => (map.has(key) ? String(map.get(key)) : null),
    key: (index: number) => Array.from(map.keys())[index] ?? null,
    removeItem: (key: string) => void map.delete(key),
    setItem: (key: string, value: string) => void map.set(key, String(value)),
  }
}

describe('task failure watcher', () => {
  const run = {
    wakeId: 'w1',
    botId: 'b1',
    status: 'failed',
    startedAt: 1_800_000_000,
    finishedAt: 1_800_000_030,
    lastError: '模型调用失败：上游超时',
  }

  test('builds deduped Chinese message with bot name, time and error summary', () => {
    expect(taskFailureMessage('早报助手', run, 1_800_000_100)).toBe(
      '助手「早报助手」唤醒失败：模型调用失败：上游超时（1 分钟前）',
    )
    const notice = taskFailureNotice('早报助手', run, 1_800_000_100)
    expect(notice.key).toBe('b1:w1')
    expect(notice.runId).toBe('w1')
    expect(notice.botId).toBe('b1')
    expect(notice.message).toContain('早报助手')
  })

  test('dedupes seen runs via storage', () => {
    const storage = memoryStorage()
    expect(loadSeenFailureRuns(storage)).toEqual([])
    markSeenFailureRuns(['b1:w1'], storage)
    markSeenFailureRuns(['b1:w1', 'b1:w2'], storage)
    expect(loadSeenFailureRuns(storage)).toEqual(['b1:w1', 'b1:w2'])
    const fresh = pickNewFailures(
      [run, { ...run, wakeId: 'w2' }, { ...run, wakeId: 'w3' }],
      ['b1:w1'],
    )
    expect(fresh.map((r) => r.wakeId)).toEqual(['w2', 'w3'])
  })

  test('keeps only the newest 200 seen ids', () => {
    const storage = memoryStorage()
    const ids = Array.from({ length: 250 }, (_, i) => 'b1:w' + i)
    markSeenFailureRuns(ids, storage)
    const seen = loadSeenFailureRuns(storage)
    expect(seen.length).toBe(200)
    expect(seen[0]).toBe('b1:w50')
    expect(seen[199]).toBe('b1:w249')
  })
})
