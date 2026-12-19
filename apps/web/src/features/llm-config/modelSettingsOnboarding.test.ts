import { describe, expect, it } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import {
  MODEL_SETTINGS_ONBOARDING_STEPS,
  ModelSettingsOnboarding,
} from './modelSettingsOnboarding'

describe('ModelSettingsOnboarding', () => {
  it('lists the three first-use model configuration steps', () => {
    expect(MODEL_SETTINGS_ONBOARDING_STEPS.length).toBe(3)
    const html = renderToStaticMarkup(createElement(ModelSettingsOnboarding))
    expect(html).toContain('第一次配置模型')
    expect(html).toContain('添加服务商')
    expect(html).toContain('测试连通性')
    expect(html).toContain('设为默认')
    expect(html).toContain('密钥只保存在网关')
  })
})
