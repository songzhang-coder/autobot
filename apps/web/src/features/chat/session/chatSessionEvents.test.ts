import { describe, expect, test } from 'bun:test'
import {
  isAbortTurnReason,
  parseBashProgressMessage,
  parseToolProgressPayload,
  resolveProgressAction,
  resolveSessionErrorOutcome,
  resolveTerminalOutcome,
} from './chatSessionEvents'

describe('resolveTerminalOutcome', () => {
  test('resolved / cancelled 不产生提示', () => {
    expect(resolveTerminalOutcome({ status: 'resolved' }).status).toBe('resolved')
    const cancelled = resolveTerminalOutcome({ status: 'canceled' })
    expect(cancelled.status).toBe('cancelled')
    expect(cancelled.notice).toBe('')
    expect(cancelled.aborted).toBe(false)
  })

  test('resultText 优先并去首行，写失败提示', () => {
    const out = resolveTerminalOutcome({
      status: 'failed',
      reason: 'model_error',
      resultText: 'upstream 401: invalid key\nsecond line',
    })
    expect(out.status).toBe('failed')
    expect(out.aborted).toBe(false)
    // P92-A：resultText 仍优先于 reason 映射，但英文错误会本地化成中文原因 + 下一步（保留原文与次行）。
    expect(out.message).toContain('登录状态或权限不足（upstream 401: invalid key）')
    expect(out.message).toContain('重新登录')
    expect(out.message.endsWith('\nsecond line')).toBe(true)
    expect(out.notice).toBe('任务失败：' + out.message)
  })

  test('缺少 resultText 时把原因码映射成可读文案', () => {
    const out = resolveTerminalOutcome({ status: 'failed', reason: 'model_error' })
    expect(out.message).toBe('模型调用失败，请检查模型服务商配置与网络连通性后重试')
    expect(out.notice).toBe('任务失败：模型调用失败，请检查模型服务商配置与网络连通性后重试')
  })

  test('中断原因只给 interrupted 提示且标记 aborted', () => {
    const out = resolveTerminalOutcome({ status: 'failed', reason: 'interrupted' })
    expect(out.aborted).toBe(true)
    expect(out.message).toBe('interrupted')
    expect(out.notice).toBe('任务已中断：interrupted')
    const silent = resolveTerminalOutcome({ status: 'failed', reason: 'aborted_tools', resultText: '' })
    expect(silent.aborted).toBe(true)
    expect(silent.notice).toBe('任务已中断：aborted_tools')
  })

  test('既无 resultText 又无 reason：空明细 + 通用失败提示', () => {
    const out = resolveTerminalOutcome({ status: 'failed' })
    expect(out.message).toBe('')
    expect(out.notice).toBe('任务失败')
  })
})

describe('isAbortTurnReason', () => {
  test('只认三种中断原因', () => {
    expect(isAbortTurnReason('aborted_streaming')).toBe(true)
    expect(isAbortTurnReason('aborted_tools')).toBe(true)
    expect(isAbortTurnReason('interrupted')).toBe(true)
    expect(isAbortTurnReason('model_error')).toBe(false)
  })
})

describe('parseToolProgressPayload', () => {
  test('缺 toolUseId 返回 null', () => {
    expect(parseToolProgressPayload({ elapsedTimeSeconds: 3 })).toBeNull()
  })

  test('读取 tool_use_id 别名与 output 回退字段', () => {
    const out = parseToolProgressPayload({
      tool_use_id: 't1',
      elapsedTimeSeconds: '2.5',
      totalLines: '12',
      output: 'tail',
    })
    expect(out).not.toBeNull()
    expect(out!.toolUseId).toBe('t1')
    expect(out!.toolName).toBe('')
    expect(out!.entry).toEqual({
      toolName: 'Bash',
      elapsedTimeSeconds: 2.5,
      totalLines: 12,
      outputTail: 'tail',
    })
  })

  test('保留 toolName 与 outputTail，非法数值归零', () => {
    const out = parseToolProgressPayload({
      toolUseId: 't2',
      toolName: 'Grep',
      elapsedTimeSeconds: 'not-a-number',
      totalLines: null,
      outputTail: 'last',
    })
    expect(out!.toolName).toBe('Grep')
    expect(out!.entry).toEqual({
      toolName: 'Grep',
      elapsedTimeSeconds: 0,
      totalLines: 0,
      outputTail: 'last',
    })
  })
})

describe('parseBashProgressMessage', () => {
  test('非进度消息与未知类型返回 null', () => {
    expect(parseBashProgressMessage({ type: 'text' })).toBeNull()
    expect(parseBashProgressMessage({ type: 'progress', data: { type: 'other' } })).toBeNull()
    expect(
      parseBashProgressMessage({ type: 'progress', data: { type: 'bash_progress' } }),
    ).toBeNull()
  })

  test('bash 进度优先 parentToolUseID，output 回退 fullOutput', () => {
    const out = parseBashProgressMessage({
      type: 'progress',
      parentToolUseID: 'parent',
      toolUseID: 'child',
      data: {
        type: 'bash_progress',
        elapsedTimeSeconds: 1.5,
        totalLines: 3,
        output: 'live',
        fullOutput: 'all',
      },
    })
    expect(out!.toolUseId).toBe('parent')
    expect(out!.toolName).toBe('Bash')
    expect(out!.entry).toEqual({
      toolName: 'Bash',
      elapsedTimeSeconds: 1.5,
      totalLines: 3,
      outputTail: 'live',
    })
  })

  test('powershell 进度可用 toolUseID 并回退 fullOutput', () => {
    const out = parseBashProgressMessage({
      type: 'progress',
      toolUseID: 'only',
      data: {
        type: 'powershell_progress',
        elapsedTimeSeconds: 1,
        fullOutput: 'ps',
      },
    })
    expect(out!.toolUseId).toBe('only')
    expect(out!.toolName).toBe('PowerShell')
    expect(out!.entry.outputTail).toBe('ps')
    expect(out!.entry.totalLines).toBe(0)
  })
})

describe('resolveProgressAction', () => {
  test('无 phase 忽略；idle 收口', () => {
    expect(resolveProgressAction('running', 'thinking', {}).kind).toBe('ignore')
    expect(resolveProgressAction('running', 'thinking', { phase: 'idle' }).kind).toBe('settle')
  })

  test('aborting：idle 时忽略，否则进入 aborting；aborting 态忽略其它 phase', () => {
    expect(resolveProgressAction('idle', '', { phase: 'aborting' }).kind).toBe('ignore')
    expect(resolveProgressAction('running', 'thinking', { phase: 'aborting' }).kind).toBe('aborting')
    expect(resolveProgressAction('aborting', 'aborting', { phase: 'thinking' }).kind).toBe('ignore')
  })

  test('迟到 queued 可覆盖可接受阶段，但不能覆盖调用模型/思考', () => {
    expect(
      resolveProgressAction('running', 'loading_context', { phase: 'queued' }).kind,
    ).toBe('run')
    expect(resolveProgressAction('running', 'thinking', { phase: 'queued' }).kind).toBe('ignore')
  })

  test('正常推进进入 run 并解析 toolName / startedAt', () => {
    const action = resolveProgressAction('idle', '', {
      phase: 'executing_tools',
      toolName: 'Bash',
      startedAt: 1700000000,
    })
    expect(action).toEqual({
      kind: 'run',
      phase: 'executing_tools',
      toolName: 'Bash',
      startedAt: 1700000000000,
    })
  })
})

describe('resolveSessionErrorOutcome', () => {
  test('main 的 runner exited 视为良性，只给中断提示', () => {
    const out = resolveSessionErrorOutcome('main', { message: 'runner exited' })
    expect(out.text).toBe('会话 runner 已退出')
    expect(out.benign).toBe(true)
    expect(out.notice).toBe('任务已中断：会话 runner 已退出')
  })

  test('非 main 不判良性；EOF 映射为可读断开文案', () => {
    const mainEof = resolveSessionErrorOutcome('main', { message: 'EOF' })
    expect(mainEof.text).toBe('会话连接已断开（EOF）')
    expect(mainEof.benign).toBe(false)
    expect(mainEof.notice).toBe('任务已中断：会话连接已断开（EOF）')
    expect(resolveSessionErrorOutcome('sub', { message: 'runner exited' }).benign).toBe(false)
    expect(resolveSessionErrorOutcome('main', { message: '' }).notice).toBe('任务已中断')
  })
})
