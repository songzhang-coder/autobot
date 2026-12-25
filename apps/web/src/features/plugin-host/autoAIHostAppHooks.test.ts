import { describe, expect, it } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import type { BotListItem } from './botListApi'
import { mainBotForSession } from './autoAIHostAppModel'
import { scanHooksAfterEarlyReturn } from './hostHooksOrder'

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
  // P108-2：扫描逻辑泛化到 hostHooksOrder.ts（覆盖 plugin-host 与 shared/ui 全部组件），
  // 这里保留对 AutoAIHostApp 的定向断言；旧实现只截取 `if (!loggedIn) {` 之后的文本找 hook。
  it('`if (!loggedIn)` 早期 return 之后不再调用 React hooks', () => {
    const result = scanHooksAfterEarlyReturn(APP)
    expect(result.components).toContain('AutoAIHostApp')
    expect(result.violations).toEqual([])
    const early = APP.indexOf('if (!loggedIn) {')
    expect(early).toBeGreaterThan(0)
  })
})
