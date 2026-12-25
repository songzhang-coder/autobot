import { describe, expect, it } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import type { BotListItem } from './botListApi'
import { mainBotForSession } from './autoAIHostAppModel'

// P107（P106-3）：AutoAIHostApp 拆分时的两条回归守卫。
// 1) 主会话 → 助手 的查找改为纯函数（供 `if (!loggedIn) return` 之后调用）。
// 2) hooks 顺序守卫：登录态早期 return 之后不得再出现任何 React hook 调用，
//    否则登录后 hooks 数量变化会触发 React #310（v0.2.101 实测整个工作台白屏报错）。
const APP = readFileSync(join(import.meta.dir, 'AutoAIHostApp.tsx'), 'utf8')

describe('mainBotForSession', () => {
  it('按会话 id 找到对应助手；空 sid 或不匹配返回 null', () => {
    const bots = [
      { id: 'b1', title: 'A', sessionId: 's-1' },
      { id: 'b2', title: 'B', sessionId: 's-2' },
    ] as unknown as BotListItem[]
    expect(mainBotForSession(bots, 's-2')?.id).toBe('b2')
    expect(mainBotForSession(bots, '  s-1  ')?.id).toBe('b1')
    expect(mainBotForSession(bots, '')).toBeNull()
    expect(mainBotForSession(bots, 'nope')).toBeNull()
    expect(mainBotForSession([], 's-1')).toBeNull()
  })
})

describe('AutoAIHostApp hooks 顺序守卫', () => {
  it('`if (!loggedIn)` 早期 return 之后不再调用 React hooks', () => {
    const early = APP.indexOf('if (!loggedIn) {')
    expect(early).toBeGreaterThan(0)
    const tail = APP.slice(early)
    const hookCalls = tail.match(/\buse[A-Z][A-Za-z0-9]*\s*(?:<[^>]*>)?\s*\(/g) || []
    expect(hookCalls).toEqual([])
  })
})
