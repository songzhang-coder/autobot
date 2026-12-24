import { describe, expect, it } from 'bun:test'
import { modelOptionsEmptyText } from './modelOptionsMessage'

describe('modelOptionsEmptyText', () => {
  it('explains the gateway default model when the llm plugin is not installed', () => {
    const text = modelOptionsEmptyText('插件未安装: llm')
    expect(text).toContain('LLM_*')
    expect(text).toContain('默认模型')
    expect(text).not.toBe('插件未安装: llm')
  })

  it('keeps other load failures visible', () => {
    expect(modelOptionsEmptyText('插件动作执行超时')).toBe('插件动作执行超时')
    expect(modelOptionsEmptyText('插件未安装: im')).toBe('插件未安装: im')
    expect(modelOptionsEmptyText('sql: no rows in result set')).toBe('sql: no rows in result set')
  })

  it('explains the gateway default model when the list cannot be loaded before any session exists', () => {
    const text = modelOptionsEmptyText('无会话的动作调用须指定终端')
    expect(text).toContain('LLM_*')
    expect(text).not.toContain('终端')
  })

  it('explains the gateway default model when the list is simply empty', () => {
    const text = modelOptionsEmptyText('')
    expect(text).toContain('LLM_*')
    expect(text).not.toContain('LLM Switch')
  })
})
