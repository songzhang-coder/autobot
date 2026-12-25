/**
 * P108-2：登录后工作台/登录门/准备工作环境页的渲染冒烟（零新依赖，react-dom/server）。
 *
 * 不用 happy-dom/jsdom：直接用已装的 react-dom/server `renderToStaticMarkup` 在 bun 里
 * 渲染纯展示组件，断言关键中文文案且不抛错。占位弹层（shared/ui Modal）用 createPortal，
 * 服务端渲染不支持，因此设置弹窗拆出的 HostBotModelSection / HostBotSettingsFooter 单独渲染，
 * 弹窗整体仍由发布前无头 Chrome 冒烟覆盖。
 */
import { afterAll, beforeAll, describe, expect, it } from 'bun:test'
import { renderToStaticMarkup } from 'react-dom/server'
import type { BotListItem } from './botListApi'
import { HostAuthGate } from './hostAuthGate'
import type { HostChatState } from './widgets/HostChat'
import { HostHome } from './widgets/HostHome'
import { HostLoginPage } from './widgets/HostLoginPage'
import { HostNoWorkspace } from './widgets/HostNoWorkspace'
import { HostBotModelSection } from './widgets/HostBotModelSection'
import { HostBotSettingsFooter } from './widgets/HostBotSettingsFooter'

const g = globalThis as { window?: unknown }
let installedWindow = false

beforeAll(() => {
  if (!g.window) {
    // 组件顶层会读 window.webkit / window.location；给一个最小 stub 让 SSR 渲染可跑。
    g.window = {
      location: {
        pathname: '/',
        search: '',
        hash: '',
        origin: 'http://127.0.0.1:8765',
        href: 'http://127.0.0.1:8765/',
      },
    }
    installedWindow = true
  }
})

afterAll(() => {
  if (installedWindow) delete g.window
})

const chat = { loggedIn: false } as HostChatState
const html = (node: React.ReactElement) => renderToStaticMarkup(node)

const modelSectionProps = {
  visible: true,
  settingVisible: () => true,
  anchorRef: () => {},
  category: '助手',
  saving: false,
  fastMode: false,
  onFastModeChange: () => {},
  modelProviderId: '',
  modelOptions: [],
  modelOptionsLoading: false,
  modelOptionsError: '',
  onModelProviderIdChange: () => {},
  subtaskModelProviderIds: [],
  onSubtaskModelProviderIdsChange: () => {},
  llmSlot: '',
  llmSlotOptions: [],
  llmSlotOptionsLoading: false,
  llmSlotOptionsError: '',
  onLlmSlotChange: () => {},
  subtaskLlmSlots: [],
  onSubtaskLlmSlotsChange: () => {},
}

describe('host render smoke (react-dom/server)', () => {
  it('renders HostAuthGate pending / login / ready states', () => {
    expect(html(<HostAuthGate loggedIn={false} authChecked nativeHost={false} chat={chat} />)).toContain(
      '正在进入工作台…',
    )
    const login = html(<HostAuthGate loggedIn={false} authChecked nativeHost chat={chat} />)
    expect(login).toContain('autobot')
    expect(login).toContain('登录')
    expect(html(<HostAuthGate loggedIn authChecked nativeHost={false} chat={chat} />)).toBe('')
  })

  it('renders HostLoginPage checking, google, sso and authorized states', () => {
    const checking = html(
      <HostLoginPage checking googleEnabled ssoEnabled={false} onProvider={() => {}} />,
    )
    expect(checking).toContain('autobot')
    expect(checking).toContain('正在检查登录态…')

    const google = html(
      <HostLoginPage googleEnabled ssoEnabled={false} onProvider={() => {}} />,
    )
    expect(google).toContain('Google 账号登录')

    const sso = html(<HostLoginPage googleEnabled={false} ssoEnabled onProvider={() => {}} />)
    expect(sso).toContain('企业 SSO 登录')

    const authorized = html(<HostLoginPage authorized onProvider={() => {}} />)
    expect(authorized).toContain('可以关闭此页，桌面端会自动进入。')
    expect(authorized).toContain('打开 autobot')
  })

  it('renders login error and provider-failure guidance in readable Chinese', () => {
    const cancelled = html(<HostLoginPage error="access_denied" onProvider={() => {}} />)
    expect(cancelled).toContain('登录已取消或未获得授权')

    const failure = html(
      <HostLoginPage providersFailure="Failed to fetch" onProvider={() => {}} />,
    )
    expect(failure).toContain('登录方式加载失败：无法连接网关')
    expect(failure).toContain('请刷新页面重试')
  })

  it('renders the HostNoWorkspace "准备工作环境" page', () => {
    const titled = html(
      <HostNoWorkspace botId="bot-1" botTitle="巡检助手" onBotReady={() => {}} />,
    )
    expect(titled).toContain('准备工作环境')
    expect(titled).toContain('为「巡检助手」新建一台云桌面')
    expect(titled).toContain('新建云桌面')
    expect(titled).toContain('安装 runtime')
    expect(titled).toContain('正在生成安装命令…')

    const untitled = html(<HostNoWorkspace botId="bot-1" onBotReady={() => {}} />)
    expect(untitled).toContain('新建一台云桌面，或在电脑上执行安装命令。')
  })

  it('renders the empty-workbench HostHome titles and create entry', () => {
    const pickWorkspace = html(
      <HostHome title="先给助手选工作环境" bots={[]} onCreate={() => {}} />,
    )
    expect(pickWorkspace).toContain('先给助手选工作环境')
    expect(pickWorkspace).toContain('新建助手')

    const bots = [{ id: 'b1', title: '巡检助手', sessionId: 's-1' }] as unknown as BotListItem[]
    const pickBot = html(<HostHome title="选一个助手" bots={bots} onOpen={() => {}} />)
    expect(pickBot).toContain('选一个助手')
    expect(pickBot).toContain('巡检助手')
  })

  it('renders the extracted model settings section and footer copy', () => {
    const section = html(<HostBotModelSection {...modelSectionProps} />)
    expect(section).toContain('主 bot 模型')
    expect(section).toContain('长任务模型')
    expect(section).toContain('主模型插槽')
    expect(section).toContain('长任务模型池')
    expect(section).toContain('快速模式')
    expect(html(<HostBotModelSection {...modelSectionProps} visible={false} />)).toBe('')

    const creating = html(
      <HostBotSettingsFooter
        mode="create"
        saving={false}
        migrating={false}
        workspaceDevice="d1"
        workspaceOptionsLoading={false}
        workspaceOptionCount={1}
        onClose={() => {}}
        onSubmit={() => {}}
      />,
    )
    expect(creating).toContain('创建')
    expect(creating).toContain('取消')

    const savingEdit = html(
      <HostBotSettingsFooter
        mode="edit"
        saving
        migrating={false}
        workspaceDevice="d1"
        workspaceOptionsLoading={false}
        workspaceOptionCount={1}
        onClose={() => {}}
        onSubmit={() => {}}
      />,
    )
    expect(savingEdit).toContain('保存中…')
  })
})
