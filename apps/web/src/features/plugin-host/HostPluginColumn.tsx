/**
 * 右侧插件列（P49-B 从 AutoAIHostApp 抽出）：
 * 展开为页签栏 + 内容；收起有页签为缩略窗（可关回图标），无页签或已关闭为右上角电脑图标。
 */
import type { MutableRefObject, ReactNode } from 'react'
import { Codicon, DS_ICON_MD, DS_ICON_SM, EmptyState, IconButton } from '@/shared/ui'
import type { ContextUsage } from '@/features/chat/contextUsage'
import type { PluginViewContribution } from '@/features/plugins/contributionHost'
import type { BotListItem } from './botListApi'
import type { SessionBucket } from './autoAIHostAppModel'
import {
  DEFAULT_PLUGIN_PANEL_WIDTH,
  MIN_PLUGIN_PANEL_WIDTH,
  type HostTab,
  type HostTabLayout,
  type HostTabType,
} from './hostContentTabs'
import { HostContentTabBar } from './widgets/HostContentTabBar'
import { HostColumnResizer } from './widgets/HostColumnResizer'
import { HostPluginPane, type PluginPaneSnapshot } from './HostPluginPane'
import { DesktopWindowControls } from '@/features/desktop-chrome/DesktopWindowControls'

export type HostPluginColumnProps = {
  layout: HostTabLayout
  pluginTabs: HostTab[]
  pluginTabTypes: HostTabType[]
  catalog: HostTabType[]
  mountedPluginTabs: HostTab[]
  shelfTabKeys: Set<string>
  pluginMaximized: boolean
  showPluginIcon: boolean
  thumbScaleVars: Record<string, string>
  chatSid: string
  buckets: Record<string, SessionBucket>
  userId: string | undefined
  bots: BotListItem[]
  migratingBotId: string
  views: PluginViewContribution[]
  paneSnapRef: MutableRefObject<Map<string, PluginPaneSnapshot>>
  contextUsage: ContextUsage | null
  pickWorkspacePage: ReactNode
  onActivate: (key: string) => void
  onClose: (key: string) => void
  onAdd: (typeId: string) => void
  onToggleMaximize: () => void
  onTogglePluginPanel: () => void
  onCollapsePluginToIcon: () => void
  onWidthChange: (width: number) => void
  getPluginMaxWidth: (rowWidth: number) => number
  onOpenSessionDetail: (sessionId: string, title?: string) => void
  onOpenSessionChanges: (sessionId: string, title?: string) => void
  onEnvPatched: (sessionId: string, env: Record<string, string>) => void
}

export function HostPluginColumn(props: HostPluginColumnProps) {
  const {
    layout,
    pluginTabs,
    pluginTabTypes,
    catalog,
    mountedPluginTabs,
    shelfTabKeys,
    pluginMaximized,
    showPluginIcon,
    thumbScaleVars,
    chatSid,
    buckets,
    userId,
    bots,
    migratingBotId,
    views,
    paneSnapRef,
    contextUsage,
    pickWorkspacePage,
    onActivate,
    onClose,
    onAdd,
    onToggleMaximize,
    onTogglePluginPanel,
    onCollapsePluginToIcon,
    onWidthChange,
    getPluginMaxWidth,
    onOpenSessionDetail,
    onOpenSessionChanges,
    onEnvPatched,
  } = props

  return (
    <>
      {/* 右侧插件列：设置 / 页签。 */}
      {layout.pluginPanelOpen && !pluginMaximized ? (
        <HostColumnResizer
          target="next"
          minWidth={MIN_PLUGIN_PANEL_WIDTH}
          maxWidth={2400}
          defaultWidth={DEFAULT_PLUGIN_PANEL_WIDTH}
          getMaxWidth={getPluginMaxWidth}
          onWidthChange={onWidthChange}
          ariaLabel="调整插件页签宽度"
        />
      ) : null}

      {/* 右侧插件列：展开为页签栏；收起有页签为缩略窗（可关回图标），无页签或已关闭为右上角电脑图标。 */}
      <section
        className={
          'host-plugin-column' +
          (layout.pluginPanelOpen ? '' : ' is-collapsed') +
          (showPluginIcon ? ' is-icon' : '') +
          (pluginMaximized ? ' is-maximized' : '')
        }
        style={
          layout.pluginPanelOpen
            ? { width: layout.pluginPanelWidth }
            : showPluginIcon
              ? undefined
              : thumbScaleVars
        }
      >
        {layout.pluginPanelOpen ? (
          <header className="host-plugin-header" data-window-drag>
            <HostContentTabBar
              tabs={pluginTabs}
              activeKey={layout.activePluginKey}
              types={pluginTabTypes}
              addTypes={catalog}
              onActivate={onActivate}
              onClose={onClose}
              onAdd={onAdd}
            />
            <div className="host-plugin-header-actions">
              <IconButton
                className="host-plugin-max-btn"
                label={pluginMaximized ? '还原插件面板' : '放大插件面板'}
                title={pluginMaximized ? '还原插件面板' : '放大插件面板'}
                onClick={onToggleMaximize}
              >
                <Codicon
                  name={pluginMaximized ? 'screen-normal' : 'screen-full'}
                  size={DS_ICON_MD}
                />
              </IconButton>
              <IconButton
                className="host-plugin-collapse-btn"
                label="收起插件页签"
                title="收起插件页签"
                onClick={onTogglePluginPanel}
              >
                <Codicon name="layout-sidebar-right-off" size={DS_ICON_MD} />
              </IconButton>
              <IconButton
                className="host-plugin-close-btn"
                label="关闭插件页签"
                title="回到电脑图标"
                onClick={onCollapsePluginToIcon}
              >
                <Codicon name="close" size={DS_ICON_MD} />
              </IconButton>
            </div>
            <DesktopWindowControls />
          </header>
        ) : null}
        <div className="host-plugin-body">
          {!pluginTabs.length ? (
            <EmptyState variant="panel" className="host-main-empty">
              点击 + 新增插件页签
            </EmptyState>
          ) : null}
          <div className="host-plugin-thumb-stage" aria-hidden={!layout.pluginPanelOpen}>
            {mountedPluginTabs.map((tab) => (
              <HostPluginPane
                key={tab.key}
                tab={tab}
                activeKey={layout.activePluginKey}
                chatSid={chatSid}
                buckets={buckets}
                userId={userId}
                bots={bots}
                migratingBotId={migratingBotId}
                views={views}
                shelfTabKeys={shelfTabKeys}
                paneSnapRef={paneSnapRef}
                contextUsage={contextUsage}
                pickWorkspacePage={pickWorkspacePage}
                onOpenSessionDetail={onOpenSessionDetail}
                onOpenSessionChanges={onOpenSessionChanges}
                onEnvPatched={onEnvPatched}
              />
            ))}
          </div>
          {!layout.pluginPanelOpen ? (
            <button
              type="button"
              className="host-plugin-thumb-hit"
              aria-label="展开插件页签"
              title="展开插件页签"
              onClick={onTogglePluginPanel}
            >
              {showPluginIcon ? (
                <Codicon name="device-desktop" size={DS_ICON_MD} />
              ) : null}
            </button>
          ) : null}
          {!layout.pluginPanelOpen && pluginTabs.length > 0 && !showPluginIcon ? (
            <IconButton
              className="host-plugin-thumb-close"
              label="关闭插件缩略窗"
              title="回到电脑图标"
              hideTooltip
              onClick={(event) => {
                event.preventDefault()
                event.stopPropagation()
                onCollapsePluginToIcon()
              }}
            >
              <Codicon name="close" size={DS_ICON_SM} />
            </IconButton>
          ) : null}
        </div>
      </section>
    </>
  )
}
