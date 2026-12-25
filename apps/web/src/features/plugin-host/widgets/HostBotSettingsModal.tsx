import { Modal, TextArea } from '@/shared/ui'
import type { HostTabType } from '../hostContentTabs'
import { HostBotSlotSection } from './HostBotSlotSection'
import { HostBotProfileSection } from './HostBotProfileSection'
import { HostBotWorkspaceSection } from './HostBotWorkspaceSection'
import { HostBotModelSection } from './HostBotModelSection'
import { HostBotSettingsFooter } from './HostBotSettingsFooter'
import { useBotSettingsModal } from './useBotSettingsModal'
import { BotPluginSections } from '@/features/plugin-center/BotPluginSections'
import { settingsDialogTitle, settingsSearchPlaceholder, toggleId } from './botSettingsModel'
import {
  BOT_SETTINGS_TAB_ENTRIES,
  tabPendingCount,
  type HostBotChannelSlotOption,
  type HostBotModalMode,
  type HostBotModelOption,
} from './botSettingsModalModel'
import type { HostBotWorkspaceOption } from './HostBotWorkspaceSection'

export const BOT_SETTINGS_TAB_TYPE_ID = 'builtin:bot-settings'

/** 旧布局里可能残留的页签类型；新路径改为居中弹窗。 */
export const BOT_SETTINGS_TAB_TYPE: HostTabType = {
  id: BOT_SETTINGS_TAB_TYPE_ID,
  title: '助手设置',
  icon: 'hubot',
}

export type { HostBotModelOption, HostBotChannelSlotOption } from './botSettingsModalModel'
export type { HostBotWorkspaceOption } from './HostBotWorkspaceSection'
export { HostBotAvatar } from './HostBotAvatar'

export type HostBotSettingsModalProps = {
  open: boolean
  mode: HostBotModalMode
  saving: boolean
  migrating?: boolean
  title: string
  duty: string
  avatarUrl: string
  modelProviderId: string
  subtaskModelProviderIds: string[]
  llmSlot: string
  subtaskLlmSlots: string[]
  fastMode: boolean
  channelSlots: string[]
  wakeSlots: string[]
  workspaceDevice: string
  currentWorkspaceDevice: string
  currentWorkspaceLabel: string
  workspaceOptions: HostBotWorkspaceOption[]
  workspaceOptionsLoading: boolean
  workspaceOptionsError: string
  modelOptions: HostBotModelOption[]
  modelOptionsLoading: boolean
  modelOptionsError: string
  channelSlotOptions: HostBotChannelSlotOption[]
  channelSlotOptionsLoading: boolean
  channelSlotOptionsError: string
  wakeSlotOptions: HostBotChannelSlotOption[]
  wakeSlotOptionsLoading: boolean
  wakeSlotOptionsError: string
  llmSlotOptions: HostBotChannelSlotOption[]
  llmSlotOptionsLoading: boolean
  llmSlotOptionsError: string
  /** 已有助手时并入这个助手的插件设置、本地、商店、合并请求。 */
  botId?: string
  focusPlugin?: string
  focusSeq?: number
  onClose: () => void
  onSubmit: () => void
  onMigrateWorkspace?: () => void
  /** 重新拉取可绑定的工作环境；新建助手时在弹窗里添加环境后调用。 */
  onRefreshWorkspaces?: () => Promise<unknown>
  onTitleChange: (value: string) => void
  onDutyChange: (value: string) => void
  onAvatarChange: (dataUrl: string) => void
  onAvatarClear: () => void
  onAvatarPickError: (message: string) => void
  onModelProviderIdChange: (value: string) => void
  onSubtaskModelProviderIdsChange: (value: string[]) => void
  onLlmSlotChange: (value: string) => void
  onSubtaskLlmSlotsChange: (value: string[]) => void
  onFastModeChange: (value: boolean) => void
  onChannelSlotsChange: (value: string[]) => void
  onWakeSlotsChange: (value: string[]) => void
  onWorkspaceDeviceChange: (value: string) => void
}

/** 助手新建 / 设置：居中弹窗，标题栏页签 + 顶部居中悬浮搜索。 */
export function HostBotSettingsModal({
  open,
  mode,
  saving,
  migrating = false,
  title,
  duty,
  avatarUrl,
  modelProviderId,
  subtaskModelProviderIds,
  llmSlot,
  subtaskLlmSlots,
  fastMode,
  channelSlots,
  wakeSlots,
  workspaceDevice,
  currentWorkspaceDevice,
  currentWorkspaceLabel,
  workspaceOptions,
  workspaceOptionsLoading,
  workspaceOptionsError,
  modelOptions,
  modelOptionsLoading,
  modelOptionsError,
  channelSlotOptions,
  channelSlotOptionsLoading,
  channelSlotOptionsError,
  wakeSlotOptions,
  wakeSlotOptionsLoading,
  wakeSlotOptionsError,
  llmSlotOptions,
  llmSlotOptionsLoading,
  llmSlotOptionsError,
  botId = '',
  focusPlugin = '',
  focusSeq = 0,
  onClose,
  onSubmit,
  onMigrateWorkspace,
  onRefreshWorkspaces,
  onTitleChange,
  onDutyChange,
  onAvatarChange,
  onAvatarClear,
  onAvatarPickError,
  onModelProviderIdChange,
  onSubtaskModelProviderIdsChange,
  onLlmSlotChange,
  onSubtaskLlmSlotsChange,
  onFastModeChange,
  onChannelSlotsChange,
  onWakeSlotsChange,
  onWorkspaceDeviceChange,
}: HostBotSettingsModalProps) {
  const channelSelected = new Set(channelSlots)
  const wakeSelected = new Set(wakeSlots)
  const toggleChannelSlot = (id: string) => onChannelSlotsChange(toggleId(channelSlots, id))
  const toggleWakeSlot = (id: string) => onWakeSlotsChange(toggleId(wakeSlots, id))
  const {
    scroller,
    active,
    tab,
    setTab,
    pendingCount,
    setPendingCount,
    query,
    setQuery,
    searchRef,
    toc,
    category,
    q,
    sectionVisible,
    settingVisible,
    scrollTo,
    onScroll,
    setAnchor,
    openPluginSettings,
    botTab,
    directory,
    noHits,
    setExtraToc,
    jumpPlugin,
    jumpSeq,
  } = useBotSettingsModal({
    open,
    mode,
    botId,
    focusPlugin,
    focusSeq,
    workspaceDevice,
    currentWorkspaceDevice,
  })

  const searchVisible = query.length > 0
  const searchPlaceholder = settingsSearchPlaceholder(tab)
  const dialogTitle = settingsDialogTitle(botId, tab)

  return (
    <Modal
      open={open}
      title={dialogTitle}
      onClose={onClose}
      closeOnEscape={!query}
      footer={
        botTab ? (
          <HostBotSettingsFooter
            mode={mode}
            saving={saving}
            migrating={migrating}
            workspaceDevice={workspaceDevice}
            workspaceOptionsLoading={workspaceOptionsLoading}
            workspaceOptionCount={workspaceOptions.length}
            onClose={onClose}
            onSubmit={onSubmit}
          />
        ) : undefined
      }
      dialogClassName="host-settings-dialog"
      bodyClassName="host-settings-body host-bot-settings-modal-body"
      className="host-settings-modal host-bot-settings-modal"
    >
      <div className="host-bot-settings-shell">
        {botId ? (
          <div className="host-settings-head" role="tablist" aria-label="设置">
            {BOT_SETTINGS_TAB_ENTRIES.map(({ id, label }) => (
              <button
                key={id}
                type="button"
                role="tab"
                aria-selected={tab === id}
                className={'host-settings-head-btn' + (tab === id ? ' is-active' : '')}
                onClick={() => setTab(id)}
              >
                {label}
                {tabPendingCount(id, pendingCount) ? (
                  <span className="pc-tab-count">{tabPendingCount(id, pendingCount)}</span>
                ) : null}
              </button>
            ))}
          </div>
        ) : null}
        {searchVisible ? (
          <label className="pc-search pc-search-float">
            <svg className="pc-search-icon" width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
              <circle cx="7" cy="7" r="4.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
              <path d="M10.5 10.5L14 14" stroke="currentColor" strokeWidth="1.5" />
            </svg>
            <input
              ref={searchRef}
              className="pc-input pc-search-input"
              type="search"
              placeholder={searchPlaceholder}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label={searchPlaceholder}
            />
          </label>
        ) : null}

        <div className={directory ? 'host-bot-settings is-modal' : 'host-bot-settings-pane'}>
          {directory ? (
            <nav className="host-bot-settings-toc" aria-label="设置目录">
              {toc.filter((row) => sectionVisible(row.id)).map((row) => (
                <button
                  key={row.id}
                  type="button"
                  className={'host-bot-settings-toc-item' + (active === row.id ? ' is-active' : '')}
                  onClick={() => scrollTo(row.id)}
                >
                  <span className="host-bot-settings-toc-label">{row.title}</span>
                </button>
              ))}
            </nav>
          ) : null}

          <div
            className={directory ? 'host-bot-settings-body' : 'host-bot-settings-list'}
            ref={scroller}
            onScroll={directory ? onScroll : undefined}
          >
            {directory && noHits ? <p className="host-bot-settings-empty">无匹配设置</p> : null}
            {botTab ? (
              <>
                {sectionVisible('profile') ? (
                  <HostBotProfileSection
                    mode={mode}
                    category={category}
                    saving={saving}
                    title={title}
                    avatarUrl={avatarUrl}
                    currentWorkspaceLabel={currentWorkspaceLabel}
                    currentWorkspaceDevice={currentWorkspaceDevice}
                    settingVisible={settingVisible}
                    anchorRef={setAnchor('profile')}
                    onTitleChange={onTitleChange}
                    onSubmit={onSubmit}
                    onAvatarChange={onAvatarChange}
                    onAvatarClear={onAvatarClear}
                    onAvatarPickError={onAvatarPickError}
                  />
                ) : null}

                {sectionVisible('workspace') ? (
                  <HostBotWorkspaceSection
                    mode={mode}
                    botId={botId || ''}
                    category={category}
                    saving={saving}
                    migrating={migrating}
                    workspaceDevice={workspaceDevice}
                    currentWorkspaceDevice={currentWorkspaceDevice}
                    currentWorkspaceLabel={currentWorkspaceLabel}
                    workspaceOptions={workspaceOptions}
                    workspaceOptionsLoading={workspaceOptionsLoading}
                    workspaceOptionsError={workspaceOptionsError}
                    settingVisible={settingVisible}
                    anchorRef={setAnchor('workspace')}
                    onWorkspaceDeviceChange={onWorkspaceDeviceChange}
                    onMigrateWorkspace={onMigrateWorkspace}
                    onRefreshWorkspaces={onRefreshWorkspaces}
                  />
                ) : null}

                <HostBotSlotSection
                  kind="channel"
                  visible={sectionVisible('channel')}
                  settingVisible={settingVisible('channel')}
                  anchorRef={setAnchor('channel')}
                  category={category}
                  options={channelSlotOptions}
                  loading={channelSlotOptionsLoading}
                  error={channelSlotOptionsError}
                  selected={channelSelected}
                  disabled={saving}
                  onToggle={toggleChannelSlot}
                />

                <HostBotSlotSection
                  kind="wake"
                  visible={sectionVisible('wake')}
                  settingVisible={settingVisible('wake')}
                  anchorRef={setAnchor('wake')}
                  category={category}
                  options={wakeSlotOptions}
                  loading={wakeSlotOptionsLoading}
                  error={wakeSlotOptionsError}
                  selected={wakeSelected}
                  disabled={saving}
                  onToggle={toggleWakeSlot}
                />

                <HostBotModelSection
                  visible={sectionVisible('model')}
                  settingVisible={settingVisible}
                  anchorRef={setAnchor('model')}
                  category={category}
                  saving={saving}
                  fastMode={fastMode}
                  onFastModeChange={onFastModeChange}
                  modelProviderId={modelProviderId}
                  modelOptions={modelOptions}
                  modelOptionsLoading={modelOptionsLoading}
                  modelOptionsError={modelOptionsError}
                  onModelProviderIdChange={onModelProviderIdChange}
                  subtaskModelProviderIds={subtaskModelProviderIds}
                  onSubtaskModelProviderIdsChange={onSubtaskModelProviderIdsChange}
                  llmSlot={llmSlot}
                  llmSlotOptions={llmSlotOptions}
                  llmSlotOptionsLoading={llmSlotOptionsLoading}
                  llmSlotOptionsError={llmSlotOptionsError}
                  onLlmSlotChange={onLlmSlotChange}
                  subtaskLlmSlots={subtaskLlmSlots}
                  onSubtaskLlmSlotsChange={onSubtaskLlmSlotsChange}
                />

                {sectionVisible('duty') ? (
                  <section className="host-bot-settings-section" ref={setAnchor('duty')}>
                    <h2 className="host-bot-settings-heading">岗位职责</h2>
                    <p className="host-bot-settings-desc">这份岗位负责的事，每轮都会带上：范围、节奏、交付、何时升级。路径、命令和操作步骤在工作目录 AGENTS.md。</p>

                    {settingVisible('duty') ? (
                      <div className="host-bot-setting">
                        <div className="host-bot-setting-title">
                          <span className="host-bot-setting-category">{category}: </span>
                          职责说明
                        </div>
                        <div className="host-bot-setting-control">
                          <TextArea
                            id="hostBotEditDuty"
                            className="host-bot-settings-textarea"
                            rows={12}
                            value={duty}
                            disabled={saving}
                            placeholder="例如：你负责本仓库 CI 变红时的首轮排查。每天看一次失败流水线，用三句话总结下一步。"
                            onChange={(event) => onDutyChange(event.target.value)}
                          />
                        </div>
                      </div>
                    ) : null}
                  </section>
                ) : null}
              </>
            ) : null}
            {botId ? (
              <BotPluginSections
                botId={botId}
                terminal={workspaceDevice || currentWorkspaceDevice}
                pane={tab}
                query={q}
                focusPlugin={jumpPlugin || focusPlugin}
                focusSeq={jumpSeq || focusSeq}
                setAnchor={setAnchor}
                scrollTo={scrollTo}
                onToc={setExtraToc}
                onPending={setPendingCount}
                onOpenSettings={openPluginSettings}
              />
            ) : null}
          </div>
        </div>
      </div>
    </Modal>
  )
}
