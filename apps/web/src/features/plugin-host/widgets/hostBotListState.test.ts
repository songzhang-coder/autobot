import { describe, expect, it } from 'bun:test'
import type { BotListItem } from '../botListApi'
import type { HostTerminalRow } from '../hostTerminalsApi'
import {
  applyBotSessionRunning,
  applyBotWakeChanged,
  botsChangeSnapshot,
  dutyTargetBot,
  keepValidLlmSlot,
  keepValidModelProviderId,
  keepValidOptionIds,
  migrateWorkspaceToastText,
  migratedBotRow,
  replaceBotInList,
  singleWorkspaceDevice,
  workspaceLabelFor,
  workspaceOptionsFromTerminals,
} from './hostBotListState'

function bot(id: string, extra: Partial<BotListItem> = {}): BotListItem {
  return { id, title: id, ...extra }
}

function terminal(id: string, extra: Partial<HostTerminalRow> = {}): HostTerminalRow {
  return {
    id,
    kind: 'client',
    displayName: '',
    label: '',
    provisionedBy: '',
    online: true,
    workspaceOk: true,
    ...extra,
  }
}

describe('hostBotListState', () => {
  it('replaceBotInList updates an existing row in place and prepends a new one', () => {
    const prev = [bot('a', { title: 'A' }), bot('b', { title: 'B' })]
    const updated = replaceBotInList(prev, bot('b', { title: 'B2' }))
    expect(updated.map((row) => row.title)).toEqual(['A', 'B2'])
    expect(updated[0]).toBe(prev[0])

    const added = replaceBotInList(prev, bot('c', { title: 'C' }))
    expect(added.map((row) => row.id)).toEqual(['c', 'a', 'b'])
  })

  it('applyBotWakeChanged patches the matching row and leaves others untouched', () => {
    const prev = [bot('a', { nextWakeAt: 't1' }), bot('b', { nextWakeAt: 't2' })]
    const next = applyBotWakeChanged(prev, {
      id: 'a',
      sessionId: 's-a',
      nextWakeAt: 't9',
      wakeText: '醒醒',
      wakeBlocks: { assistant: '醒醒' },
      wakeCron: [{ id: 'c1', expr: '0 9 * * *' }],
    })
    expect(next).not.toBe(prev)
    expect(next[0]?.nextWakeAt).toBe('t9')
    expect(next[0]?.wakeText).toBe('醒醒')
    expect(next[0]?.wakeBlocks).toEqual({ assistant: '醒醒' })
    expect(next[0]?.wakeCron).toEqual([{ id: 'c1', expr: '0 9 * * *' }])
    expect(next[1]).toBe(prev[1])

    const missing = applyBotWakeChanged(prev, {
      id: 'nope',
      sessionId: '',
      nextWakeAt: 't3',
      wakeText: '',
      wakeBlocks: {},
      wakeCron: [],
    })
    expect(missing).toBe(prev)
  })

  it('applyBotSessionRunning flips only the matching task running flag', () => {
    const prev = [
      bot('a', { tasks: [{ sessionId: 'task-1', title: '长任务', running: false }] }),
      bot('b', { tasks: [{ sessionId: 'task-2', title: '另一个', running: true }] }),
    ]
    const started = applyBotSessionRunning(prev, 'task-1', true)
    expect(started).not.toBe(prev)
    expect(started[0]?.tasks?.[0]?.running).toBe(true)
    expect(started[1]).toBe(prev[1])

    const same = applyBotSessionRunning(prev, 'task-2', true)
    expect(same).toBe(prev)

    const unknown = applyBotSessionRunning(prev, 'task-x', false)
    expect(unknown).toBe(prev)
  })

  it('botsChangeSnapshot reports count, main session ids only and migrating id', () => {
    const bots = [
      bot('a', { sessionId: 's-a' }),
      bot('b', { sessionId: '', migrating: true }),
    ]
    expect(botsChangeSnapshot(bots, false, false, '')).toEqual({
      count: 2,
      loading: false,
      sessionIds: ['s-a'],
      bots,
      migratingBotId: 'b',
    })
    expect(botsChangeSnapshot([bot('a', { sessionId: 's-a' })], true, true, ' a ').migratingBotId).toBe('a')
    expect(botsChangeSnapshot([], false, false, '')).toEqual({
      count: 0,
      loading: false,
      sessionIds: [],
      bots: [],
      migratingBotId: '',
    })
  })

  it('dutyTargetBot prefers the first bot with empty duty', () => {
    const filled = bot('a', { duty: '值班' })
    const empty = bot('b', { duty: '  ' })
    expect(dutyTargetBot([filled, empty])).toBe(empty)
    expect(dutyTargetBot([filled])).toBe(filled)
    expect(dutyTargetBot([])).toBeUndefined()
  })

  it('workspaceOptionsFromTerminals keeps usable rows and labels them', () => {
    const rows: HostTerminalRow[] = [
      terminal('rt-1', { displayName: '桌面一' }),
      terminal('rt-2', { workspaceOk: false, provisionedBy: 'platform', label: '平台机' }),
      terminal('rt-3', { workspaceOk: false, displayName: '不可用' }),
            terminal('', { workspaceOk: false, displayName: '空 id' }),
    ]
    const { terminalsById, options } = workspaceOptionsFromTerminals(rows)
    expect(Object.keys(terminalsById)).toEqual(['rt-1', 'rt-2', 'rt-3'])
    expect(options).toEqual([
      { value: 'rt-1', label: '桌面一' },
      { value: 'rt-2', label: '平台机' },
    ])
  })

  it('keeps only option ids still present in the fresh rows', () => {
    const rows = [{ value: 'm1' }, { value: 'm2' }]
    expect(keepValidOptionIds(['m2', 'gone', 'm1'], rows)).toEqual(['m2', 'm1'])
    expect(keepValidModelProviderId('m2', rows)).toBe('m2')
    expect(keepValidModelProviderId('gone', rows)).toBe('')
    expect(keepValidModelProviderId('', rows)).toBe('')
    expect(keepValidLlmSlot('m1', rows)).toBe('m1')
    expect(keepValidLlmSlot('gone', rows)).toBe('')
    expect(keepValidLlmSlot('', rows)).toBe('')
  })

  it('workspaceLabelFor falls back to the device id', () => {
    const options = [{ value: 'rt-1', label: '桌面一' }]
    expect(workspaceLabelFor(options, 'rt-1')).toBe('桌面一')
    expect(workspaceLabelFor(options, 'rt-9')).toBe('rt-9')
    expect(workspaceLabelFor(options, '  ')).toBe('')
  })

  it('singleWorkspaceDevice preselected only when exactly one option exists', () => {
    expect(singleWorkspaceDevice([{ value: 'rt-1', label: '一' }])).toBe('rt-1')
    expect(singleWorkspaceDevice([])).toBeNull()
    expect(singleWorkspaceDevice([{ value: 'rt-1', label: '一' }, { value: 'rt-2', label: '二' }])).toBeNull()
  })

  it('migrateWorkspaceToastText mentions copied file count only when files moved', () => {
    expect(migrateWorkspaceToastText('桌面二', 3)).toBe('已迁移到 桌面二（3 个文件）')
    expect(migrateWorkspaceToastText('桌面二', 0)).toBe('已切换到 桌面二')
  })

  it('migratedBotRow clears migrating and applies migrated workspace fields', () => {
    const row = migratedBotRow(bot('a', { migrating: true, workspaceDevice: 'rt-1' }), {
      workspaceDevice: 'rt-2',
      workspaceDeviceLabel: '桌面二',
    })
    expect(row.migrating).toBe(false)
    expect(row.workspaceDevice).toBe('rt-2')
    expect(row.workspaceDeviceLabel).toBe('桌面二')
  })
})
