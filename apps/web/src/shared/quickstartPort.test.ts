import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, test } from 'bun:test'

const repoRoot = join(import.meta.dir, '..', '..', '..', '..')

const quickstart = readFileSync(join(repoRoot, 'scripts', 'quickstart.sh'), 'utf8')

describe('quickstart 网关端口选择', () => {
  test('WS_PORT 环境变量优先于 .env，缺省回退 8765', () => {
    expect(quickstart).toContain('PORT="${WS_PORT:-$(read_env_value WS_PORT)}"')
    expect(quickstart).toContain('PORT="${PORT:-8765}"')
  })

  test('后台启动时把选定端口传给网关进程', () => {
    expect(quickstart).toMatch(/WS_PORT="\$2" exec \.\/dist\/server\/agent-go/)
  })

  test('健康检查与访问提示使用同一端口', () => {
    expect(quickstart).toContain('http://127.0.0.1:${PORT}/healthz')
    expect(quickstart).toContain('登录页：  http://127.0.0.1:${PORT}/')
  })

  test('帮助文本说明 WS_PORT 的优先级', () => {
    expect(quickstart).toContain('WS_PORT           网关端口（优先于 .env')
  })
})

describe('quickstart 首次上手提示（P97：模型改由部署配置）', () => {
  test('模型配置指向 .env 的 LLM_* 环境变量', () => {
    expect(quickstart).not.toContain('/settings/models')
    expect(quickstart).toContain('LLM_PROVIDER')
    expect(quickstart).toContain('LLM_API_KEY')
  })
})
