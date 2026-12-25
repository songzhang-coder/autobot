import { describe, expect, it } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

const dir = import.meta.dir
const read = (name: string) => readFileSync(join(dir, name), 'utf8')

// 切片 5E：auto-ai 助手还没有工作区时的「准备工作环境」页（新建云桌面 / 本机安装命令 / 上线自动接入）。
describe('HostNoWorkspace setup page (from auto-ai)', () => {
  it('offers cloud desktop creation, local install commands and polling bind', () => {
    const src = read('HostNoWorkspace.tsx')
    expect(src).toContain('准备工作环境')
    expect(src).toContain('新建云桌面')
    expect(src).toContain('createCloudTerminal')
    expect(src).toContain('createLocalTerminal')
    expect(src).toContain('fetchHostTerminals')
    expect(src).toContain('migrateBotWorkspace')
    expect(src).toContain('工作区没有记到这个助手上')
    expect(src).toContain("provisionedBy !== 'platform'")
  })

  it('wires the setup page into AutoAIHostApp when the main bot has no workspace', () => {
    const app = read('../AutoAIHostApp.tsx')
    expect(app).toContain("import { HostNoWorkspace } from './widgets/HostNoWorkspace'")
    expect(app).toContain('botWorkspaceDeviceOf(mainBot)')
    expect(app).toContain('onWorkspaceBotReady')
    expect(app).toContain('setupPage || pickWorkspacePage')
  })

  it('ships host-no-workspace styles', () => {
    const css = read('../../../autoai-host.css')
    expect(css).toContain('.host-no-workspace {')
    expect(css).toContain('.host-no-workspace-install')
    expect(css).toContain('.host-no-workspace-copy')
  })
})
