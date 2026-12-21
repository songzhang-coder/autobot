import { afterAll, beforeAll, describe, expect, it } from 'bun:test'
import { setCurrentAuthUser } from '@/shared/authRuntime'
import { ChatSessionRegistry } from './chatSessions'

type Raw = Record<string, unknown>

setCurrentAuthUser({ id: 'u1', user: 'u1' })

function setup() {
  let clock = 1000
  const registry = new ChatSessionRegistry((fn) => fn(), () => clock)
  const transitions: string[] = []
  registry.subscribeRunning((sid, running) => {
    transitions.push(`${sid}:${running ? 'running' : 'idle'}`)
  })
  return {
    registry,
    transitions,
    tick(ms: number) {
      clock += ms
    },
  }
}

function settled(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 5))
}

function snapshot(sessionId: string, data: Raw = {}): Raw {
  return { type: 'session.snapshot', sessionId, data: { items: [], ...data } }
}

function progress(sessionId: string, phase: string, extra: Raw = {}): Raw {
  return { type: 'turn.progress', sessionId, data: { phase, ...extra } }
}

function terminal(sessionId: string, status = 'resolved', reason = '', runId = 'main'): Raw {
  return { type: 'turn.terminal', sessionId, runId, data: { status, reason } }
}

function assistantMessage(index: number, text: string): Raw {
  return {
    type: 'assistant',
    uuid: `a-${index}`,
    message: { role: 'assistant', content: [{ type: 'text', text }] },
  }
}

function assistant(sessionId: string, index: number, text: string): Raw {
  return {
    type: 'item.completed',
    sessionId,
    runId: 'main',
    data: {
      itemId: `a-${index}`,
      index,
      itemKind: 'assistant',
      message: assistantMessage(index, text),
    },
  }
}

async function attached(registry: ChatSessionRegistry, sid: string, data: Raw = {}) {
  registry.ensure(sid)
  registry.dispatch(snapshot(sid, data))
  await settled()
}

describe('ChatSession turn state', () => {
  it('beginTurn → progress → terminal ends idle', async () => {
    const { registry, tick, transitions } = setup()
    await attached(registry, 's1')
    const session = registry.ensure('s1')

    session.beginTurn('hello')
    expect(registry.snapshot('s1').turn).toBe('running')
    expect(registry.snapshot('s1').stage?.phase).toBe('loading_context')

    tick(500)
    registry.dispatch(
      progress('s1', 'calling_model', {
        contextUsage: { totalTokens: 1000, rawMaxTokens: 10000, percentage: 10 },
      }),
    )
    expect(registry.snapshot('s1').stage).toEqual({
      startedAt: 1500,
      phase: 'calling_model',
      toolName: '',
    })
    expect(registry.snapshot('s1').contextUsage?.percentage).toBe(10)

    registry.dispatch(terminal('s1'))
    const snap = registry.snapshot('s1')
    expect(snap.turn).toBe('idle')
    expect(snap.stage).toBeNull()
    expect(snap.notice).toBe('')
    expect(snap.contextUsage?.percentage).toBe(10)
    expect(transitions).toEqual(['s1:running', 's1:idle'])
  })

  it('reattach keeps server phase startedAt instead of resetting to now', async () => {
    const { registry, tick } = setup()
    await attached(registry, 's1', {
      running: true,
      phase: 'thinking',
      startedAt: '2026-11-20T09:00:00.000Z',
    })
    expect(registry.snapshot('s1').stage).toEqual({
      startedAt: Date.parse('2026-11-20T09:00:00.000Z'),
      phase: 'thinking',
      toolName: '',
    })

    tick(60_000)
    registry.dispatch(
      snapshot('s1', {
        running: true,
        phase: 'thinking',
        startedAt: '2026-11-20T09:00:00.000Z',
      }),
    )
    expect(registry.snapshot('s1').stage?.startedAt).toBe(
      Date.parse('2026-11-20T09:00:00.000Z'),
    )

    registry.dispatch(
      progress('s1', 'thinking', { startedAt: '2026-11-20T09:00:00.000Z' }),
    )
    expect(registry.snapshot('s1').stage?.startedAt).toBe(
      Date.parse('2026-11-20T09:00:00.000Z'),
    )
  })

  it('takes operatedFiles from session.snapshot (server authority)', async () => {
    const { registry } = setup()
    await attached(registry, 's1', {
      operatedFiles: ['/home/autoai/src/a.ts', 'src/b.ts'],
    })
    expect(registry.snapshot('s1').operatedFiles).toEqual(['/home/autoai/src/a.ts', 'src/b.ts'])

    registry.dispatch({
      type: 'session.snapshot',
      sessionId: 's1',
      data: { operatedFiles: ['/home/autoai/src/a.ts', 'src/c.ts'] },
    })
    expect(registry.snapshot('s1').operatedFiles).toEqual(['/home/autoai/src/a.ts', 'src/c.ts'])
  })

  it('keeps two interleaved sessions independent', async () => {
    const { registry, transitions } = setup()
    await attached(registry, 'a')
    await attached(registry, 'b')

    registry.ensure('a').beginTurn('first')
    registry.dispatch(progress('b', 'calling_model'))
    registry.dispatch(progress('a', 'executing_tools', { toolName: 'Bash' }))
    expect(transitions).toEqual(['a:running', 'b:running'])

    registry.dispatch(terminal('b'))
    expect(registry.snapshot('b').turn).toBe('idle')
    expect(registry.snapshot('a').turn).toBe('running')
    expect(registry.snapshot('a').stage?.toolName).toBe('Bash')

    registry.dispatch(terminal('a'))
    expect(transitions).toEqual(['a:running', 'b:running', 'b:idle', 'a:idle'])
  })

  it('aborting one session leaves the other running', async () => {
    const { registry } = setup()
    await attached(registry, 'a')
    await attached(registry, 'b')
    registry.dispatch(progress('a', 'calling_model'))
    registry.dispatch(progress('b', 'calling_model'))

    registry.dispatch(progress('a', 'aborting'))
    registry.dispatch(progress('a', 'calling_model'))
    expect(registry.snapshot('a').turn).toBe('aborting')
    expect(registry.snapshot('b').turn).toBe('running')

        registry.dispatch(terminal('a', 'failed', 'aborted_streaming'))
    expect(registry.snapshot('a').turn).toBe('idle')
    expect(registry.snapshot('a').notice).toBe('任务已中断：aborted_streaming')
    expect(registry.snapshot('b').turn).toBe('running')
    // 用户主动中断不补可见错误气泡，避免把「中断」画成失败。
    expect(systemTexts(registry, 'a')).toEqual([])
  })

  it('turn.terminal failure keeps a readable system message in the timeline', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(progress('s1', 'calling_model'))
    registry.dispatch({
      type: 'turn.terminal',
      sessionId: 's1',
      runId: 'main',
      data: { status: 'failed', reason: 'model_error' },
    })
    const snap = registry.snapshot('s1')
    expect(snap.turn).toBe('idle')
    expect(snap.notice).toContain('任务失败')
    expect(systemTexts(registry, 's1')).toEqual([
      '模型调用失败，请检查模型服务商配置与网络连通性后重试',
    ])
  })

  it('turn.terminal failure prefers resultText over the reason code', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    const resultText =
      'Post "http://127.0.0.1:9/v1/chat/completions": dial tcp 127.0.0.1:9: connect: connection refused'
    registry.dispatch({
      type: 'turn.terminal',
      sessionId: 's1',
      runId: 'main',
      data: { status: 'failed', reason: 'model_error', resultText },
    })
    // P92-A：resultText 仍是首选来源（不落到 reason 的 model_error 文案），但英文错误会本地化。
    const texts = systemTexts(registry, 's1')
    expect(texts).toHaveLength(1)
    expect(texts[0]).toContain('无法连接模型服务或网关')
    expect(texts[0]).toContain('重新发送')
    expect(texts[0]).not.toContain('模型调用失败')
    expect(registry.snapshot('s1').notice).toBe('任务失败：' + texts[0])
  })

  it('does not duplicate the visible error delivered before turn.terminal', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    const text = '模型调用失败，请检查模型服务商配置与网络连通性后重试'
    registry.dispatch(systemMessage('s1', 0, text))
    registry.dispatch({
      type: 'turn.terminal',
      sessionId: 's1',
      runId: 'main',
      data: { status: 'failed', reason: 'model_error' },
    })
    expect(systemTexts(registry, 's1')).toEqual([text])
  })

  it('ignores tool progress after the terminal', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(progress('s1', 'calling_model'))
    registry.dispatch(terminal('s1'))
    registry.dispatch({
      type: 'tool.progress',
      sessionId: 's1',
      data: { toolUseId: 't1', toolName: 'Bash', elapsedTimeSeconds: 3 },
    })
    expect(registry.snapshot('s1').turn).toBe('idle')
    expect(registry.snapshot('s1').stage).toBeNull()
  })

  it('tool.progress lifts stage from thinking to the active tool', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(progress('s1', 'thinking'))
    expect(registry.snapshot('s1').stage?.phase).toBe('thinking')

    registry.dispatch({
      type: 'tool.progress',
      sessionId: 's1',
      data: { toolUseId: 't1', toolName: 'Read', elapsedTimeSeconds: 1 },
    })
    expect(registry.snapshot('s1').stage).toEqual({
      startedAt: expect.any(Number),
      phase: 'executing_tools',
      toolName: 'Read',
    })

    registry.dispatch({
      type: 'tool.progress',
      sessionId: 's1',
      data: { toolUseId: 't2', toolName: 'Bash', elapsedTimeSeconds: 0 },
    })
    expect(registry.snapshot('s1').stage?.toolName).toBe('Bash')
  })

  it('session.error on main ends the turn with a notice', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(progress('s1', 'calling_model'))
    registry.dispatch({
      type: 'session.error',
      sessionId: 's1',
      eventId: 'e1',
      data: { message: 'boom' },
    })
    expect(registry.snapshot('s1').turn).toBe('idle')
    // P92-A：未识别的英文消息不再裸回显，补中文原因与下一步。
    const notice = registry.snapshot('s1').notice
    expect(notice.startsWith('任务已中断：会话执行失败：boom')).toBe(true)
    expect(notice).toContain('重新发送')
  })

  it('fail() ends a locally started turn', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    const session = registry.ensure('s1')
    session.beginTurn('hi')
    session.fail('网关拒绝')
    expect(registry.snapshot('s1').turn).toBe('idle')
    expect(registry.snapshot('s1').notice).toBe('网关拒绝')
  })
})

describe('ChatSession attach', () => {
  it('attach snapshot running overrides the state', async () => {
    const { registry } = setup()
    await attached(registry, 's1', { running: true, phase: 'executing_tools', toolName: 'Grep' })
    expect(registry.snapshot('s1').turn).toBe('running')
    expect(registry.snapshot('s1').stage?.toolName).toBe('Grep')

    await attached(registry, 's1', { running: false })
    expect(registry.snapshot('s1').turn).toBe('idle')
  })

  it('queues envelopes until the snapshot is applied, then replays them in order', async () => {
    const { registry } = setup()
    registry.ensure('s1')
    registry.dispatch(progress('s1', 'calling_model'))
    registry.dispatch(terminal('s1'))
    expect(registry.snapshot('s1').turn).toBe('idle')
    expect(registry.snapshot('s1').timeline.mode).toBe('loading')

    registry.dispatch(snapshot('s1', { running: true, phase: 'calling_model' }))
    await settled()
    expect(registry.snapshot('s1').turn).toBe('idle')
  })

  it('snapshot without history still attaches and flushes queued terminal', async () => {
    const { registry } = setup()
    registry.ensure('s1')
    registry.ensure('s1').beginTurn('hi')
    registry.dispatch({
      type: 'session.error',
      sessionId: 's1',
      runId: 'main',
      eventId: 'err-1',
      data: { message: 'cursor API key exchange failed (401): Invalid User API Key' },
    })
    expect(registry.snapshot('s1').turn).toBe('running')

    registry.dispatch({
      type: 'session.snapshot',
      sessionId: 's1',
      data: { running: false },
    })
    await settled()
    expect(registry.snapshot('s1').turn).toBe('idle')
    expect(registry.snapshot('s1').notice).toContain('Invalid User API Key')
  })

  it('first attach asks the timeline to land on the latest', async () => {
    const { registry } = setup()
    const session = registry.ensure('s1')
    const el = {
      scrollHeight: 4000,
      scrollTop: 0,
      clientHeight: 400,
      addEventListener() {},
      removeEventListener() {},
    } as unknown as HTMLElement
    session.bindScroll(el)
    // 与执行页签同形：附着下发 units，直接灌 displayUnits。
    registry.dispatch(
      snapshot('s1', {
        units: [
          {
            kind: 'message',
            type: 'assistant',
            label: 'Assistant',
            text: 'latest',
            html: '',
            renderAsMarkdown: true,
            scheduled: false,
            pending: false,
            channelInbound: false,
          },
        ],
      }),
    )
    await settled()
    expect(registry.snapshot('s1').timeline.scrollToBottom).toBe(true)
  })

  it('places queued messages already in the snapshot into their slot', async () => {
    const { registry } = setup()
    registry.ensure('s1')
    registry.dispatch(assistant('s1', 0, 'hello'))
    registry.dispatch(
      snapshot('s1', {
        items: [
          {
            index: 0,
            message: assistantMessage(0, 'hello'),
          },
        ],
      }),
    )
    await settled()
    const blocks = registry.snapshot('s1').timeline.blocks
    expect(blocks.length).toBe(1)
  })

  it('detach queues live envelopes until the next attach', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(progress('s1', 'calling_model'))
    registry.detachAll()
    registry.dispatch(terminal('s1'))
    expect(registry.snapshot('s1').turn).toBe('running')

    registry.dispatch(snapshot('s1', { running: true, phase: 'calling_model' }))
    await settled()
    expect(registry.snapshot('s1').turn).toBe('idle')
  })

  it('drops envelopes for sessions nobody subscribed to', async () => {
    const { registry, transitions } = setup()
    registry.dispatch(progress('ghost', 'calling_model'))
    expect(registry.get('ghost')).toBeUndefined()
    expect(transitions).toEqual([])
  })

  it('delivers the idle transition even when a listener releases the session in the same tick', async () => {
    const { registry, transitions } = setup()
    registry.subscribeRunning((sid, running) => {
      if (!running) registry.drop(sid)
    })
    await attached(registry, 's1')
    registry.dispatch(progress('s1', 'calling_model'))
    registry.dispatch(terminal('s1'))
    expect(registry.get('s1')).toBeUndefined()
    expect(transitions).toEqual(['s1:running', 's1:idle'])
  })
})

function user(sessionId: string, index: number, text: string): Raw {
  return {
    type: 'item.completed',
    sessionId,
    runId: 'main',
    data: {
      itemId: `u-${index}`,
      index,
      itemKind: 'user',
      message: { type: 'user', message: { role: 'user', content: [{ type: 'text', text }] } },
    },
  }
}

function beatDelta(sessionId: string, index: number, text: string, beat: string): Raw {
  return {
    type: 'item.completed',
    sessionId,
    runId: 'main',
    data: {
      itemId: `b-${index}`,
      index,
      itemKind: 'user',
      scheduledTrigger: true,
      beat,
      message: { type: 'user', message: { role: 'user', content: [{ type: 'text', text }] } },
    },
  }
}

function removed(sessionId: string, index: number): Raw {
  return { type: 'item.removed', sessionId, runId: 'main', data: { index } }
}

/** 服务端失败收尾先发的可见错误消息（item.completed, message type=system）。 */
function systemMessage(sessionId: string, index: number, text: string): Raw {
  return {
    type: 'item.completed',
    sessionId,
    runId: 'main',
    data: {
      itemId: `sys-${index}`,
      index,
      itemKind: 'system',
      message: { type: 'system', content: text, subtype: 'error' },
    },
  }
}

function systemTexts(registry: ChatSessionRegistry, sid: string): string[] {
  return registry
    .snapshot(sid)
    .timeline.blocks.flatMap((block) => block.units)
    .filter((unit) => unit.kind === 'message' && unit.type === 'system')
    .map((unit) => (unit.kind === 'message' ? unit.text : ''))
}

function userUnits(registry: ChatSessionRegistry, sid: string) {
  return registry
    .snapshot(sid)
    .timeline.blocks.flatMap((block) => block.units)
    .filter((unit) => unit.kind === 'message' && unit.type === 'user')
}

describe('ChatSession recall', () => {
  const g = globalThis as { window?: Record<string, unknown> }
  const prevWindow = g.window
  beforeAll(() => {
    g.window = { ...(prevWindow || {}), __AUTOAI_API_ORIGIN__: 'http://test.local', setTimeout }
  })
  afterAll(() => {
    g.window = prevWindow
  })

  it('marks only the latest user message as recallable', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(user('s1', 0, 'first'))
    registry.dispatch(assistant('s1', 1, 'reply'))
    registry.dispatch(user('s1', 2, 'second'))
    const units = userUnits(registry, 's1')
    expect(units.map((u) => (u.kind === 'message' ? u.recallable === true : false))).toEqual([
      false,
      true,
    ])
  })

  it('posts the target, refills the draft and drops removed messages', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(user('s1', 0, 'first'))
    registry.dispatch(assistant('s1', 1, 'reply'))
    const recalled: string[] = []
    registry.subscribeRecalled((sid, text) => recalled.push(`${sid}:${text}`))
    const realFetch = globalThis.fetch
    let body = ''
    globalThis.fetch = (async (_url: unknown, init?: RequestInit) => {
      body = String(init?.body || '')
      registry.dispatch(removed('s1', 1))
      registry.dispatch(removed('s1', 0))
      return new Response(null, { status: 204 })
    }) as typeof fetch
    try {
      await registry.recall('s1')
    } finally {
      globalThis.fetch = realFetch
    }
    expect(JSON.parse(body)).toEqual({ index: 0 })
    expect(recalled).toEqual(['s1:first'])
    expect(userUnits(registry, 's1')).toEqual([])
  })

  it('recalls the pending echo before it reaches the timeline', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.ensure('s1').beginTurn('typo')
    expect(registry.snapshot('s1').timeline.pendingEcho?.recallable).toBe(true)
    const realFetch = globalThis.fetch
    let body = ''
    globalThis.fetch = (async (_url: unknown, init?: RequestInit) => {
      body = String(init?.body || '')
      return new Response(null, { status: 204 })
    }) as typeof fetch
    try {
      await registry.recall('s1')
    } finally {
      globalThis.fetch = realFetch
    }
    expect(JSON.parse(body)).toEqual({ index: -1 })
    const snap = registry.snapshot('s1')
    expect(snap.timeline.pendingEcho).toBeNull()
    expect(snap.turn).toBe('idle')
  })
})

describe('ChatSession beats', () => {
  it('draws intro as 开工, wake as Wake, dream as Dream, resume as Resume; spoken user stays a bubble', async () => {
    const { registry } = setup()
    await attached(registry, 's1')
    registry.dispatch(beatDelta('s1', 0, '向用户介绍你自己，并立刻按岗位职责开始工作。', 'intro'))
    registry.dispatch(assistant('s1', 1, '我是值班同事，接下来按岗位职责开工。'))
    registry.dispatch(beatDelta('s1', 2, '继续岗位职责。', 'wake'))
    registry.dispatch(assistant('s1', 3, '巡检IM。'))
    registry.dispatch(beatDelta('s1', 4, '做梦巩固：整理记忆并晋升可复用流程为工作区技能。', 'dream'))
    registry.dispatch(assistant('s1', 5, '已写入技能。'))
    registry.dispatch(beatDelta('s1', 6, '', 'resume'))
    registry.dispatch(assistant('s1', 7, '接着做。'))
    registry.dispatch(user('s1', 8, '你好'))
    const units = registry
      .snapshot('s1')
      .timeline.blocks.flatMap((block) => block.units)
      .filter((unit) => unit.kind === 'message')
    expect(
      units.map((u) =>
        u.kind === 'message' ? { type: u.type, label: u.label, text: u.text, recallable: !!u.recallable } : u,
      ),
    ).toEqual([
      {
        type: 'beat',
        label: '开工',
        text: '向用户介绍你自己，并立刻按岗位职责开始工作。',
        recallable: false,
      },
      {
        type: 'assistant',
        label: '',
        text: '我是值班同事，接下来按岗位职责开工。',
        recallable: false,
      },
      { type: 'beat', label: 'Wake', text: '继续岗位职责。', recallable: false },
      { type: 'assistant', label: '', text: '巡检IM。', recallable: false },
      {
        type: 'beat',
        label: 'Dream',
        text: '做梦巩固：整理记忆并晋升可复用流程为工作区技能。',
        recallable: false,
      },
      { type: 'assistant', label: '', text: '已写入技能。', recallable: false },
      { type: 'beat', label: 'Resume', text: '', recallable: false },
      { type: 'assistant', label: '', text: '接着做。', recallable: false },
      { type: 'user', label: 'User · agent=u1', text: '你好', recallable: true },
    ])
  })
})
