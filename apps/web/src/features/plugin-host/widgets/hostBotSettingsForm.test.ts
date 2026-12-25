import { describe, expect, it } from 'bun:test'
import type { BotListItem } from '../botListApi'
import {
  botCreatePayload,
  botFormForItem,
  botSubmitErrorText,
  botUpdatePayload,
  botWorkspaceValidationError,
} from './hostBotSettingsForm'

const item = {
  id: 'b1',
  title: '调研助手',
  duty: '每天看 CI',
  avatarUrl: 'data:image/jpeg;base64,x',
  modelProviderId: 'p1',
  subtaskModelProviderIds: ['p2'],
  fastMode: true,
  channelSlots: ['c1'],
  wakeSlots: ['w1'],
  workspaceDevice: 'rt-1',
  workspaceDeviceLabel: '云桌面 1',
  sessionIds: ['s1'],
} as unknown as BotListItem

describe('hostBotSettingsForm', () => {
  it('maps a bot into editable form values and back into create/update payloads', () => {
    const form = botFormForItem(item)
    expect(form.title).toBe('调研助手')
    expect(form.duty).toBe('每天看 CI')
    expect(form.modelProviderId).toBe('p1')
    expect(form.subtaskModelProviderIds).toEqual(['p2'])
    expect(form.fastMode).toBe(true)
    expect(form.channelSlots).toEqual(['c1'])
    expect(form.wakeSlots).toEqual(['w1'])
    expect(form.workspaceDevice).toBe('rt-1')
    expect(form.currentWorkspaceLabel).toBe('云桌面 1')
    expect(botCreatePayload(form, '云桌面 1').workspaceDeviceLabel).toBe('云桌面 1')
    expect(botUpdatePayload(form).title).toBe('调研助手')
  })

  it('maps llm slot bindings into form values and payloads', () => {
    const bot = {
      ...item,
      llmSlot: ' llm/main ',
      subtaskLlmSlots: ['llm/sub', 'llm/sub', ' '],
    } as unknown as BotListItem
    const form = botFormForItem(bot)
    expect(form.llmSlot).toBe('llm/main')
    expect(form.subtaskLlmSlots).toEqual(['llm/sub'])
    expect(botCreatePayload(form, '云桌面 1').llmSlot).toBe('llm/main')
    expect(botCreatePayload(form, '云桌面 1').subtaskLlmSlots).toEqual(['llm/sub'])
    expect(botUpdatePayload(form).llmSlot).toBe('llm/main')
    expect(botUpdatePayload(form).subtaskLlmSlots).toEqual(['llm/sub'])
  })

  it('explains missing workspace before create and formats submit failures', () => {
    expect(botWorkspaceValidationError(0, '')).toBe('请先在远控设置添加可用环境，再创建助手')
    expect(botWorkspaceValidationError(2, '')).toBe('请选择工作环境')
    expect(botWorkspaceValidationError(2, 'rt-1')).toBeNull()
        // P86-A：保存失败文案改为「原因 + 下一步」，原文仍兜底（分支细节见 botSubmitFailureText.test.ts）。
    expect(botSubmitErrorText('create', new Error('boom'))).toContain('创建助手失败：boom')
    expect(botSubmitErrorText('create', new Error('boom'))).toContain('稍后重试')
    expect(botSubmitErrorText('edit', '')).toContain('保存助手设置失败：未知错误')
  })
})
