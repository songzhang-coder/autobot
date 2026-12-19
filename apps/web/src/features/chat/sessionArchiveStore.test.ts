import { describe, expect, it } from 'bun:test'
import {
  archivedSessionLabel,
  parseArchivedSessions,
  removeArchivedSession,
  upsertArchivedSession,
} from './sessionArchiveStore'

describe('sessionArchiveStore', () => {
  it('parses valid entries from storage and drops malformed rows', () => {
    const raw = JSON.stringify([
      { id: 's1', title: '会话一', archivedAt: 100 },
      { id: 's2', title: '', archivedAt: 200 },
      { id: '', title: '无效', archivedAt: 1 },
      null,
      'oops',
    ])
    const list = parseArchivedSessions(raw)
    expect(list.map((x) => x.id)).toEqual(['s2', 's1'])
    expect(archivedSessionLabel(list[0])).toBe('s2')
    expect(archivedSessionLabel(list[1])).toBe('会话一')
    expect(parseArchivedSessions('not-json')).toEqual([])
  })

  it('upserts newest first and removes restored sessions by id', () => {
    let list = upsertArchivedSession([], { id: 's1', title: '一', archivedAt: 1 })
    list = upsertArchivedSession(list, { id: 's2', title: '二', archivedAt: 2 })
    expect(list.map((x) => x.id)).toEqual(['s2', 's1'])
    list = upsertArchivedSession(list, { id: 's1', title: '一改', archivedAt: 3 })
    expect(list.map((x) => x.id)).toEqual(['s1', 's2'])
    expect(list[0].title).toBe('一改')
    expect(removeArchivedSession(list, 's1').map((x) => x.id)).toEqual(['s2'])
  })
})
