import { describe, expect, it } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { probeResultHint } from './probeResultHint'

// P40-A：模型服务商「测试连通性」失败时，页面只显示原始英文错误（API Key 错、Base URL 错、
// 超时/DNS 失败等），用户不知道下一步该改哪里。这里把常见失败翻译成可操作的中文提示。
describe('model probe failure hints', () => {
  it('returns no hint for a successful probe', () => {
    expect(probeResultHint({ ok: true, status: 200 })).toBe('')
  })

  it('maps auth failures to key/permission guidance', () => {
    for (const status of [401, 403]) {
      const hint = probeResultHint({ ok: false, status, message: 'unauthorized' })
      expect(hint).toContain('API Key')
      expect(hint).toContain('权限')
    }
  })

  it('maps 404 to base URL and model name checks', () => {
    const hint = probeResultHint({ ok: false, status: 404, message: 'Not Found' })
    expect(hint).toContain('Base URL')
    expect(hint).toContain('模型名')
  })

  it('maps rate limits and server errors to retry guidance', () => {
    expect(probeResultHint({ ok: false, status: 429 })).toContain('稍后重试')
    expect(probeResultHint({ ok: false, status: 502 })).toContain('5xx')
  })

  it('recognises DNS, connection refused, timeout, model and TLS errors without status', () => {
    expect(probeResultHint({ ok: false, message: 'dial tcp: lookup api.example.com: no such host' })).toContain('域名')
    expect(probeResultHint({ ok: false, message: 'dial tcp 127.0.0.1:11434: connect: connection refused' })).toContain('连接被拒绝')
    expect(probeResultHint({ ok: false, message: 'context deadline exceeded' })).toContain('超时')
    expect(probeResultHint({ ok: false, message: 'model gpt-9 does not exist' })).toContain('模型名')
    expect(probeResultHint({ ok: false, message: 'x509: certificate signed by unknown authority' })).toContain('证书')
  })

  it('falls back to a checklist for unknown failures', () => {
    const hint = probeResultHint({ ok: false, status: 400, message: 'bad request' })
    expect(hint).toContain('Base URL')
    expect(hint).toContain('API Key')
    expect(hint).toContain('模型名')
  })
})

describe('model settings wiring', () => {
  it('renders next-step hints for failed probes', () => {
    const src = readFileSync(join(import.meta.dir, 'ModelSettingsPanel.tsx'), 'utf8')
    expect(src).toContain("import { probeResultHint } from './probeResultHint'")
    expect(src).toContain('!result.ok && probeResultHint(result)')
  })
})
