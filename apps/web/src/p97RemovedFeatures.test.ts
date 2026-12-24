import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, test } from 'bun:test'

// P97：守卫测试——Web 端「会话归档」与「模型设置」入口/组件/API 调用已彻底移除。
const REPO_ROOT = resolve(import.meta.dir, '../../..')
const WEB_SRC = join(REPO_ROOT, 'apps/web/src')

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) walk(p, out)
    else out.push(p)
  }
  return out
}

describe('P97 removed features', () => {
  test('llm-config 整目录已删除', () => {
    expect(existsSync(join(WEB_SRC, 'features/llm-config'))).toBe(false)
  })

  test('归档/模型设置专用文件已删除', () => {
    const names = [
      'features/chat/sessionArchiveStore.ts',
      'features/chat/sessionArchiveStore.test.ts',
      'features/chat/sessionArchiveError.ts',
      'features/chat/sessionArchiveError.test.ts',
      'features/plugin-host/widgets/HostSessionArchiveControls.tsx',
      'features/plugin-host/widgets/HostSessionArchiveControls.test.ts',
      'features/plugin-host/widgets/hostSessionArchiveModel.ts',
      'features/plugin-host/widgets/hostSessionArchiveModel.test.ts',
      'features/plugin-host/widgets/sessionArchiveFailureText.ts',
      'features/plugin-host/widgets/sessionArchiveFailureText.test.ts',
    ]
    for (const name of names) {
      expect(existsSync(join(WEB_SRC, name))).toBe(false)
    }
  })

  test('路由与源码不再引用 llm-config / 模型设置 / 会话归档', () => {
    const routes = readFileSync(join(WEB_SRC, 'app/routes.tsx'), 'utf8')
    expect(routes).not.toContain('/settings/models')
    const files = [
      ...walk(join(WEB_SRC, 'features/plugin-host')),
      ...walk(join(WEB_SRC, 'features/chat')),
    ].filter((p) => /\.(ts|tsx)$/.test(p) && !p.endsWith('p97RemovedFeatures.test.ts'))
    const banned = [
      'llm-config',
      'ModelSettings',
      'ModelStatusBanner',
      'OnboardingCard',
      'HostSessionArchive',
      'sessionArchive',
      'archiveSession',
      'restoreSession',
      '/api/sessions/archive',
      '/api/llm/providers',
      '/api/llm/status',
      '/settings/models',
    ]
    const hits: string[] = []
    for (const file of files) {
      const text = readFileSync(file, 'utf8')
      for (const needle of banned) {
        if (text.includes(needle)) hits.push(`${file.replace(REPO_ROOT + '/', '')}: ${needle}`)
      }
    }
    expect(hits).toEqual([])
  })
})
