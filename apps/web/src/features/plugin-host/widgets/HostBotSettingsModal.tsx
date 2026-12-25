import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import {
  Button,
  Checkbox,
  Combobox,
  Modal,
  TextArea,
} from '@/shared/ui'
import { setPluginRequestScope } from '@/features/plugins/contributionHost'
import type { HostTabType } from '../hostContentTabs'
import { modelOptionsEmptyText } from '../modelOptionsMessage'
import { HostBotSlotSection } from './HostBotSlotSection'
import { HostBotProfileSection } from './HostBotProfileSection'
import {
  HostBotWorkspaceSection,
  type HostBotWorkspaceOption,
} from './HostBotWorkspaceSection'
import { useBotSettingsSearch } from './useBotSettingsSearch'
import {
  BotPluginSections,
  type BotPluginTocItem,
  type BotSettingsTab,
} from '@/features/plugin-center/BotPluginSections'
import {
  BASE_TOC,
  buildSettingsCatalog,
  noSettingsSearchHits,
  sectionHasVisibleHit,
  settingHasVisibleHit,
  settingsDialogTitle,
  settingsSearchPlaceholder,
  settingsSubmitDisabled,
  settingsTocFor,
  toggleId,
  visibleSettingIdsFor,
  type SettingHit,
} from './botSettingsModel'

export const BOT_SETTINGS_TAB_TYPE_ID = 'builtin:bot-settings'

/** 旧布局里可能残留的页签类型；新路径改为居中弹窗。 */
export const BOT_SETTINGS_TAB_TYPE: HostTabType = {
  id: BOT_SETTINGS_TAB_TYPE_ID,
  title: '助手设置',
  icon: 'hubot',
}

export type HostBotModelOption = { value: string; label: string }

export type { HostBotWorkspaceOption } from './HostBotWorkspaceSection'
export { HostBotAvatar } from './HostBotAvatar'

export type HostBotChannelSlotOption = {
  value: string
  label: string
  /** 其他助手也绑了该插槽时的提示（可多绑）。 */
  occupiedBy?: string
}

export type HostBotSettingsModalProps = {
  open: boolean
  mode: 'create' | 'edit'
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
  const subtaskSelected = new Set(subtaskModelProviderIds)
  const subtaskLlmSelected = new Set(subtaskLlmSlots)
  const channelSelected = new Set(channelSlots)
  const wakeSelected = new Set(wakeSlots)
  const toggleSubtaskModel = (id: string) =>
    onSubtaskModelProviderIdsChange(toggleId(subtaskModelProviderIds, id))
  const toggleSubtaskLlmSlot = (id: string) =>
    onSubtaskLlmSlotsChange(toggleId(subtaskLlmSlots, id))
  const toggleChannelSlot = (id: string) => onChannelSlotsChange(toggleId(channelSlots, id))
  const toggleWakeSlot = (id: string) => onWakeSlotsChange(toggleId(wakeSlots, id))
  const scroller = useRef<HTMLDivElement | null>(null)
  const anchors = useRef(new Map<string, HTMLElement>())
  const [active, setActive] = useState<string>(BASE_TOC[0].id)
  const [extraToc, setExtraToc] = useState<BotPluginTocItem[]>([])
  const [tab, setTab] = useState<BotSettingsTab>('bot')
  const [pendingCount, setPendingCount] = useState(0)
  const [jumpPlugin, setJumpPlugin] = useState('')
  const [jumpSeq, setJumpSeq] = useState(0)
  const { query, setQuery, searchRef } = useBotSettingsSearch(open)
  const toc = settingsTocFor(botId, tab, extraToc)
  const category = mode === 'create' ? '新建助手' : '助手'
  const modelEmpty = modelOptionsEmptyText(modelOptionsError)
  const modelPlaceholder = modelOptionsLoading ? '加载模型…' : '选择模型服务'
  const llmSlotEmpty = modelOptionsEmptyText(llmSlotOptionsError)
  const llmSlotPlaceholder = llmSlotOptionsLoading ? '加载模型插槽…' : '选择模型插槽'
  const q = query.trim().toLowerCase()

  const settingsCatalog = useMemo<SettingHit[]>(() => buildSettingsCatalog(mode), [mode])

  const visibleSettingIds = useMemo(
    () => visibleSettingIdsFor(settingsCatalog, query),
    [query, settingsCatalog],
  )

  const sectionVisible = useCallback(
    (id: string) => sectionHasVisibleHit(id, extraToc, settingsCatalog, visibleSettingIds),
    [extraToc, settingsCatalog, visibleSettingIds],
  )

  const settingVisible = useCallback(
    (id: string) => settingHasVisibleHit(id, visibleSettingIds),
    [visibleSettingIds],
  )

  const scrollTo = useCallback((id: string) => {
    const box = scroller.current
    const el = anchors.current.get(id)
    if (!box || !el) return
    box.scrollTo({ top: el.offsetTop, behavior: 'smooth' })
    setActive(id)
  }, [])

  const onScroll = useCallback(() => {
    const box = scroller.current
    if (!box) return
    const top = box.scrollTop + 24
    let current = toc[0]?.id || BASE_TOC[0].id
    for (const row of toc) {
      if (!sectionVisible(row.id)) continue
      const el = anchors.current.get(row.id)
      if (el && el.offsetTop <= top) current = row.id
    }
    setActive(current)
  }, [sectionVisible, toc])

  useEffect(() => {
    onScroll()
  }, [onScroll, visibleSettingIds])

  const setAnchor = (id: string) => (el: HTMLElement | null) => {
    if (el) anchors.current.set(id, el)
    else anchors.current.delete(id)
  }

  const footer = (
    <div className="host-bot-settings-actions is-modal">
      <Button variant="ghost" disabled={saving || migrating} onClick={onClose}>
        取消
      </Button>
      <Button
        variant="primary"
        disabled={
          settingsSubmitDisabled(
            mode,
            saving,
            migrating,
            workspaceDevice,
            workspaceOptionsLoading,
            workspaceOptions.length,
          )
        }
        onClick={onSubmit}
      >
        {saving
          ? mode === 'create'
            ? '创建中…'
            : '保存中…'
          : mode === 'create'
            ? '创建'
            : '保存'}
      </Button>
    </div>
  )

  const botTab = !botId || tab === 'bot'
  const pluginTab = tab === 'plugins'
  const directory = botTab || pluginTab
  const noHits = noSettingsSearchHits(query, botTab, pluginTab, visibleSettingIds, extraToc.length)

  if (open && botId) setPluginRequestScope(botId, workspaceDevice || currentWorkspaceDevice)
  else setPluginRequestScope('', '')
  useEffect(() => () => setPluginRequestScope('', ''), [])

  useEffect(() => {
    if (botId) return
    setExtraToc([])
    setTab('bot')
  }, [botId])

  useEffect(() => {
    if (!focusPlugin) return
    setTab('plugins')
  }, [focusPlugin, focusSeq])

  const openPluginSettings = useCallback((plugin: string) => {
    setJumpPlugin(plugin)
    setJumpSeq((n) => n + 1)
    setTab('plugins')
  }, [])

  const searchVisible = query.length > 0
  const searchPlaceholder = settingsSearchPlaceholder(tab)
  const dialogTitle = settingsDialogTitle(botId, tab)

  return (
    <Modal
      open={open}
      title={dialogTitle}
      onClose={onClose}
      closeOnEscape={!query}
      footer={botTab ? footer : undefined}
      dialogClassName="host-settings-dialog"
      bodyClassName="host-settings-body host-bot-settings-modal-body"
      className="host-settings-modal host-bot-settings-modal"
    >
      <div className="host-bot-settings-shell">
        {botId ? (
          <div className="host-settings-head" role="tablist" aria-label="设置">
            {(
              [
                ['bot', 'bot设置'],
                ['plugins', '插件设置'],
                ['installed', '本地'],
                ['store', '商店'],
                ['mrs', '待合并'],
              ] as const
            ).map(([id, label]) => (
              <button
                key={id}
                type="button"
                role="tab"
                aria-selected={tab === id}
                className={'host-settings-head-btn' + (tab === id ? ' is-active' : '')}
                onClick={() => setTab(id)}
              >
                {label}
                {id === 'mrs' && pendingCount ? <span className="pc-tab-count">{pendingCount}</span> : null}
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
          {botTab ? (<>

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

          {sectionVisible('model') ? (
            <section className="host-bot-settings-section" ref={setAnchor('model')}>
              <h2 className="host-bot-settings-heading">模型</h2>
              <p className="host-bot-settings-desc">主会话模型（含 Realtime 语音）；长任务另选；长任务可多选轮询</p>

              {settingVisible('fast-mode') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    快速模式
                  </div>
                  <div className="host-bot-setting-desc">
                    开启后本尊主会话走 Realtime 文本会话追加（与语音同一套 Realtime 协议）。主 bot 模型选 Realtime。长任务仍为完整工具环。默认关闭。
                  </div>
                  <div className="host-bot-setting-control">
                    <Checkbox
                      id="hostBotEditFastMode"
                      label="启用快速模式"
                      checked={fastMode}
                      disabled={saving}
                      onChange={() => onFastModeChange(!fastMode)}
                    />
                  </div>
                </div>
              ) : null}

              {settingVisible('main-model') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    主 bot 模型
                  </div>
                  <div className="host-bot-setting-desc">
                    可选的模型服务商来自 llm 插件；不选择时使用网关默认模型（部署配置的环境变量 LLM_*）。Realtime 协议同时用于通话与快速模式
                  </div>
                  <div className="host-bot-setting-control">
                    <Combobox
                      id="hostBotEditModel"
                      value={modelProviderId}
                      options={modelOptions}
                      placeholder={modelPlaceholder}
                      emptyText={modelEmpty}
                      clearable
                      disabled={saving || modelOptionsLoading}
                      onChange={onModelProviderIdChange}
                      aria-label="主 bot 模型"
                    />
                  </div>
                </div>
              ) : null}


              {settingVisible('subtask-model') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    长任务模型
                  </div>
                  <div className="host-bot-setting-desc">
                    可多选；每新建一条长任务按勾选顺序轮询一台。不选则与主 bot 相同。
                  </div>
                  <div className="host-bot-setting-control host-bot-setting-checks">
                    {modelOptionsLoading ? (
                      <div className="host-bot-setting-desc">加载模型…</div>
                    ) : modelOptions.length === 0 ? (
                      <div className="host-bot-setting-desc">{modelEmpty}</div>
                    ) : (
                      modelOptions.map((opt) => (
                        <Checkbox
                          key={opt.value}
                          id={'hostBotEditSubtaskModel-' + opt.value}
                          label={opt.label}
                          checked={subtaskSelected.has(opt.value)}
                          disabled={saving}
                          onChange={() => toggleSubtaskModel(opt.value)}
                        />
                      ))
                    )}
                  </div>
                </div>
              ) : null}

              {settingVisible('llm-slot') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    主模型插槽
                  </div>
                  <div className="host-bot-setting-desc">
                    可选的模型插槽来自插件登记（llm 插件 listLlmSlots）；选中后由插件 syncModel 把服务商写入会话模型键。不选时用网关默认模型
                  </div>
                  <div className="host-bot-setting-control">
                    <Combobox
                      id="hostBotEditLlmSlot"
                      value={llmSlot}
                      options={llmSlotOptions}
                      placeholder={llmSlotPlaceholder}
                      emptyText={llmSlotEmpty}
                      clearable
                      disabled={saving || llmSlotOptionsLoading}
                      onChange={onLlmSlotChange}
                      aria-label="主模型插槽"
                    />
                  </div>
                </div>
              ) : null}

              {settingVisible('subtask-llm-slots') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    长任务模型池
                  </div>
                  <div className="host-bot-setting-desc">
                    可多选；每新建一条长任务按勾选顺序轮询一条插槽。不选则与主模型相同。
                  </div>
                  <div className="host-bot-setting-control host-bot-setting-checks">
                    {llmSlotOptionsLoading ? (
                      <div className="host-bot-setting-desc">加载模型插槽…</div>
                    ) : llmSlotOptions.length === 0 ? (
                      <div className="host-bot-setting-desc">{llmSlotEmpty}</div>
                    ) : (
                      llmSlotOptions.map((opt) => (
                        <Checkbox
                          key={opt.value}
                          id={'hostBotEditSubtaskLlmSlot-' + opt.value}
                          label={opt.label}
                          checked={subtaskLlmSelected.has(opt.value)}
                          disabled={saving}
                          onChange={() => toggleSubtaskLlmSlot(opt.value)}
                        />
                      ))
                    )}
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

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
          </>) : null}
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
