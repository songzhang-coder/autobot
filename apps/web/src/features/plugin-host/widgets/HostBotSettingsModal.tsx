import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type KeyboardEvent as ReactKeyboardEvent,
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
import {
  BotPluginSections,
  type BotPluginTocItem,
  type BotSettingsTab,
} from '@/features/plugin-center/BotPluginSections'
import { createCloudTerminal, createLocalTerminal } from '@/features/plugin-center/plugin-sdk'
import {
  detectRuntimePlatform,
  fetchRuntimeArtifactStatus,
  runtimeArtifactReadinessText,
} from '@/features/plugin-center/runtimeArtifactStatus'
import { ModelSettingsPanel } from '@/features/llm-config/ModelSettingsPanel'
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

export type HostBotWorkspaceOption = { value: string; label: string }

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
  onFastModeChange: (value: boolean) => void
  onChannelSlotsChange: (value: string[]) => void
  onWakeSlotsChange: (value: string[]) => void
  onWorkspaceDeviceChange: (value: string) => void
}

const AVATAR_SIZE = 128

async function readAvatarFile(file: File): Promise<string> {
  const bitmap = await createImageBitmap(file)
  const canvas = document.createElement('canvas')
  canvas.width = AVATAR_SIZE
  canvas.height = AVATAR_SIZE
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('无法处理图片')
  const scale = Math.max(AVATAR_SIZE / bitmap.width, AVATAR_SIZE / bitmap.height)
  const w = bitmap.width * scale
  const h = bitmap.height * scale
  ctx.drawImage(bitmap, (AVATAR_SIZE - w) / 2, (AVATAR_SIZE - h) / 2, w, h)
  bitmap.close()
  const dataUrl = canvas.toDataURL('image/jpeg', 0.85)
  if (dataUrl.length > 180_000) throw new Error('图片太大，请换一张')
  return dataUrl
}

export function HostBotAvatar({
  title,
  avatarUrl,
  size = 'md',
}: {
  title: string
  avatarUrl?: string
  size?: 'md' | 'lg' | 'xl'
}) {
  const initial = (title || '助').trim().charAt(0).toUpperCase() || '助'
  const src = String(avatarUrl || '').trim()
  return (
    <span
      className={
        'host-bot-avatar' +
        (size === 'lg' ? ' is-lg' : '') +
        (size === 'xl' ? ' is-xl' : '')
      }
      aria-hidden
    >
      {src ? <img src={src} alt="" /> : <span className="host-bot-avatar-initial">{initial}</span>}
    </span>
  )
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
  onFastModeChange,
  onChannelSlotsChange,
  onWakeSlotsChange,
  onWorkspaceDeviceChange,
}: HostBotSettingsModalProps) {
  const subtaskSelected = new Set(subtaskModelProviderIds)
  const channelSelected = new Set(channelSlots)
  const wakeSelected = new Set(wakeSlots)
  const toggleSubtaskModel = (id: string) =>
    onSubtaskModelProviderIdsChange(toggleId(subtaskModelProviderIds, id))
  const toggleChannelSlot = (id: string) => onChannelSlotsChange(toggleId(channelSlots, id))
  const toggleWakeSlot = (id: string) => onWakeSlotsChange(toggleId(wakeSlots, id))
  // 新建助手且还没有可用环境时，允许直接在这里添加本机或云桌面：
  // 远控设置在已有助手里，第一个助手创建前没有入口。
  const [addingEnv, setAddingEnv] = useState(false)
  const [addEnvError, setAddEnvError] = useState('')
  const [installCmds, setInstallCmds] = useState<{ label: string; cmd: string }[] | null>(null)
  const addLocalEnv = async () => {
    setAddingEnv(true)
    setAddEnvError('')
    try {
      const platform = detectRuntimePlatform()
      const status = await fetchRuntimeArtifactStatus(platform)
      if (!status.available) {
        setInstallCmds(null)
        setAddEnvError(runtimeArtifactReadinessText(status, platform).text)
        return
      }
      const res = await createLocalTerminal()
      setInstallCmds([
        { label: 'Windows', cmd: res.installCmds.windows },
        { label: 'macOS', cmd: res.installCmds.mac },
        { label: 'Linux', cmd: res.installCmds.linux },
      ])
    } catch (err) {
      setAddEnvError(err instanceof Error ? err.message : String(err))
    } finally {
      setAddingEnv(false)
    }
  }
  const addCloudEnv = async () => {
    setAddingEnv(true)
    setAddEnvError('')
    try {
      await createCloudTerminal('ubuntu')
      await onRefreshWorkspaces?.()
    } catch (err) {
      setAddEnvError(err instanceof Error ? err.message : String(err))
    } finally {
      setAddingEnv(false)
    }
  }
  const avatarInputRef = useRef<HTMLInputElement | null>(null)
  const searchRef = useRef<HTMLInputElement | null>(null)
  const queryEmptyRef = useRef(true)
  const scroller = useRef<HTMLDivElement | null>(null)
  const anchors = useRef(new Map<string, HTMLElement>())
  const [active, setActive] = useState<string>(BASE_TOC[0].id)
  const [extraToc, setExtraToc] = useState<BotPluginTocItem[]>([])
  const [tab, setTab] = useState<BotSettingsTab>('bot')
  const [pendingCount, setPendingCount] = useState(0)
  const [jumpPlugin, setJumpPlugin] = useState('')
  const [jumpSeq, setJumpSeq] = useState(0)
  const [query, setQuery] = useState('')
  const toc = settingsTocFor(botId, tab, extraToc)
  const category = mode === 'create' ? '新建助手' : '助手'
  const modelEmpty = modelOptionsEmptyText(modelOptionsError)
  const modelPlaceholder = modelOptionsLoading ? '加载模型…' : '选择模型服务'
  const pickAvatar = () => avatarInputRef.current?.click()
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

  useEffect(() => {
    if (!open) {
      setQuery('')
      queryEmptyRef.current = true
    }
  }, [open])

  /** 从空变为有内容时聚焦搜索框，便于接着改字；清空后隐藏。 */
  useEffect(() => {
    if (!open) return
    const empty = !query
    if (queryEmptyRef.current && !empty) searchRef.current?.focus()
    queryEmptyRef.current = empty
  }, [open, query])

  const setAnchor = (id: string) => (el: HTMLElement | null) => {
    if (el) anchors.current.set(id, el)
    else anchors.current.delete(id)
  }

  /** 弹窗内直接打字即唤出搜索：焦点不在其它表单控件上时，按键写入搜索框。 */
  useEffect(() => {
    if (!open) return
    const isOtherEditable = (el: EventTarget | null): boolean => {
      if (!(el instanceof HTMLElement)) return false
      if (el === searchRef.current) return false
      if (el.isContentEditable) return true
      const tag = el.tagName
      return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
    }
    const onKey = (ev: globalThis.KeyboardEvent) => {
      if (ev.defaultPrevented || ev.isComposing) return
      if (ev.metaKey || ev.ctrlKey || ev.altKey) return
      if (isOtherEditable(ev.target)) return
      if (ev.target === searchRef.current) return

      if (ev.key === 'Escape') {
        if (!query) return
        ev.preventDefault()
        ev.stopPropagation()
        setQuery('')
        return
      }
      if (ev.key === 'Backspace') {
        if (!query) return
        ev.preventDefault()
        setQuery((prev) => prev.slice(0, -1))
        return
      }
      if (ev.key.length !== 1) return
      ev.preventDefault()
      setQuery((prev) => prev + ev.key)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [open, query])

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
  const modelTab = tab === 'models'
  const pluginTab = tab === 'plugins'
  const directory = (botTab || pluginTab) && !modelTab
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

  const searchVisible = query.length > 0 && !modelTab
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
                ['models', '模型'],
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
            <section className="host-bot-settings-section" ref={setAnchor('profile')}>
              <h2 className="host-bot-settings-heading">
                {mode === 'create' ? '新建助手' : '资料'}
              </h2>
              <p className="host-bot-settings-desc">名称与头像会显示在左栏助手列表里</p>

              {mode === 'edit' &&
              settingVisible('env') &&
              (currentWorkspaceLabel || currentWorkspaceDevice) ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    所在环境
                  </div>
                  <div className="host-bot-setting-desc">
                    {currentWorkspaceLabel || currentWorkspaceDevice}
                    {currentWorkspaceDevice &&
                    currentWorkspaceLabel &&
                    currentWorkspaceLabel !== currentWorkspaceDevice
                      ? ` · ${currentWorkspaceDevice}`
                      : ''}
                  </div>
                </div>
              ) : null}

              {settingVisible('name') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    名称
                  </div>
                  <div className="host-bot-setting-control">
                    <input
                      id="hostBotEditTitle"
                      className="host-bot-settings-input"
                      value={title}
                      placeholder="助手名称"
                      disabled={saving}
                      onChange={(event) => onTitleChange(event.target.value)}
                      onKeyDown={(event: ReactKeyboardEvent<HTMLInputElement>) => {
                        if (event.key === 'Enter') {
                          event.preventDefault()
                          onSubmit()
                        }
                      }}
                    />
                  </div>
                </div>
              ) : null}

              {settingVisible('avatar') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    头像
                  </div>
                  <div className="host-bot-setting-desc">
                    点击头像或按钮更换；正方形图片效果更好
                  </div>
                  <div className="host-bot-setting-control">
                    <div className="host-bot-settings-avatar-row">
                      <button
                        type="button"
                        className="host-bot-avatar-picker is-settings"
                        disabled={saving}
                        onClick={pickAvatar}
                        aria-label="更换头像"
                        title="更换头像"
                      >
                        <HostBotAvatar title={title || '助手'} avatarUrl={avatarUrl} size="lg" />
                      </button>
                      <div className="host-bot-settings-avatar-actions">
                        <button
                          type="button"
                          className="host-bot-settings-btn"
                          disabled={saving}
                          onClick={pickAvatar}
                        >
                          更换头像
                        </button>
                        {avatarUrl ? (
                          <button
                            type="button"
                            className="host-bot-settings-btn"
                            disabled={saving}
                            onClick={onAvatarClear}
                          >
                            移除
                          </button>
                        ) : null}
                      </div>
                    </div>
                    <input
                      ref={avatarInputRef}
                      type="file"
                      accept="image/*"
                      hidden
                      onChange={(event: ChangeEvent<HTMLInputElement>) => {
                        const file = event.target.files?.[0] || null
                        event.target.value = ''
                        if (!file) return
                        void readAvatarFile(file)
                          .then(onAvatarChange)
                          .catch((error) => {
                            onAvatarPickError(
                              String(error instanceof Error ? error.message : error),
                            )
                          })
                      }}
                    />
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

          {sectionVisible('workspace') ? (
            <section className="host-bot-settings-section" ref={setAnchor('workspace')}>
              <h2 className="host-bot-settings-heading">工作环境</h2>
              <p className="host-bot-settings-desc">
                {mode === 'create'
                  ? '创建助手必须选择一台可用工作环境'
                  : '迁移会拷贝岗位目录与记忆到目标机，并改助手绑定'}
              </p>

              {settingVisible('workspace') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    目标环境
                  </div>
                  {mode === 'edit' && (currentWorkspaceLabel || currentWorkspaceDevice) ? (
                    <div className="host-bot-setting-desc">
                      当前：{currentWorkspaceLabel || currentWorkspaceDevice}
                    </div>
                  ) : null}
                  <div className="host-bot-setting-control">
                    <Combobox
                      id="hostBotEditWorkspace"
                      value={workspaceDevice}
                      options={workspaceOptions}
                      placeholder={
                        workspaceOptionsLoading
                          ? '加载工作环境…'
                          : mode === 'create'
                            ? '必选：选择工作环境'
                            : '选择可绑定的工作环境'
                      }
                      emptyText={
                        workspaceOptionsError ||
                        (mode === 'create'
                          ? '暂无可用环境。用下方的「添加本机」或「新建 Ubuntu 云桌面」添加'
                          : '暂无在线工作环境')
                      }
                      clearable={false}
                      disabled={saving || migrating || workspaceOptionsLoading}
                      onChange={onWorkspaceDeviceChange}
                      aria-label="工作环境"
                    />
                  </div>
                  {mode === 'create' && !workspaceOptionsLoading && !workspaceOptions.length ? (
                    <div className="host-bot-setting-control" style={{ marginTop: 8 }}>
                      <div className="host-bot-setting-desc">
                        还没有可用的工作环境。添加本机并在目标机执行安装命令，或新建云桌面（需要 Docker）；上线后点「刷新」再选择。
                      </div>
                      <div className="host-bot-settings-avatar-actions" style={{ marginTop: 8, gap: 8 }}>
                        <button
                          type="button"
                          className="host-bot-settings-btn"
                          disabled={addingEnv || saving}
                          onClick={() => void addLocalEnv()}
                        >
                          添加本机
                        </button>
                        <button
                          type="button"
                          className="host-bot-settings-btn"
                          disabled={addingEnv || saving}
                          onClick={() => void addCloudEnv()}
                        >
                          新建 Ubuntu 云桌面
                        </button>
                        <button
                          type="button"
                          className="host-bot-settings-btn"
                          disabled={addingEnv || saving || !onRefreshWorkspaces}
                          onClick={() => void onRefreshWorkspaces?.()}
                        >
                          刷新
                        </button>
                      </div>
                      {addEnvError ? (
                        <div className="host-bot-setting-desc" role="alert" style={{ marginTop: 8 }}>
                          {addEnvError}
                        </div>
                      ) : null}
                      {installCmds ? (
                        <div style={{ marginTop: 8 }}>
                          <div className="host-bot-setting-desc">
                            复制对应系统的命令，在目标机执行，等它上线后点「刷新」。
                          </div>
                          {installCmds.map((row) => (
                            <div key={row.label} style={{ marginTop: 6 }}>
                              <div className="host-bot-settings-avatar-actions" style={{ gap: 8 }}>
                                <span>{row.label}</span>
                                <button
                                  type="button"
                                  className="host-bot-settings-btn"
                                  onClick={() => void navigator.clipboard?.writeText(row.cmd)}
                                >
                                  复制
                                </button>
                              </div>
                              <pre style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-all', margin: '4px 0 0' }}>
                                {row.cmd}
                              </pre>
                            </div>
                          ))}
                        </div>
                      ) : null}
                    </div>
                  ) : null}
                  {mode === 'edit' && onMigrateWorkspace ? (
                    <div className="host-bot-settings-avatar-actions" style={{ marginTop: 8 }}>
                      <button
                        type="button"
                        className="host-bot-settings-btn"
                        disabled={
                          saving ||
                          migrating ||
                          !workspaceDevice ||
                          workspaceDevice === currentWorkspaceDevice
                        }
                        onClick={onMigrateWorkspace}
                      >
                        {migrating ? '迁移中…' : '迁移到此环境'}
                      </button>
                    </div>
                  ) : null}
                </div>
              ) : null}
            </section>
          ) : null}

          {sectionVisible('channel') ? (
            <section className="host-bot-settings-section" ref={setAnchor('channel')}>
              <h2 className="host-bot-settings-heading">channel</h2>
              <p className="host-bot-settings-desc">
                选择插件登记的 channel 插槽；入站消息会进本助手，Reply 从对应插槽回发
              </p>

              {settingVisible('channel') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    channel
                  </div>
                  <div className="host-bot-setting-desc">
                    可多选。同一插槽可被多个助手同时绑定；入站会复制到每一份。
                  </div>
                  <div className="host-bot-setting-control host-bot-setting-checks">
                    {channelSlotOptionsLoading ? (
                      <div className="host-bot-setting-desc">加载 channel…</div>
                    ) : channelSlotOptions.length === 0 ? (
                      <div className="host-bot-setting-desc">
                        {channelSlotOptionsError ||
                          '暂无 channel 插槽。插槽由 IM 插件登记；在该助手设置的「商店」页签安装 IM 插件。没有配置插件商店时无法安装 IM 插件'}
                      </div>
                    ) : (
                      channelSlotOptions.map((opt) => (
                        <Checkbox
                          key={opt.value}
                          id={'hostBotEditChannel-' + opt.value}
                          label={
                            opt.occupiedBy
                              ? `${opt.label}（另有：${opt.occupiedBy}）`
                              : opt.label
                          }
                          checked={channelSelected.has(opt.value)}
                          disabled={saving}
                          onChange={() => toggleChannelSlot(opt.value)}
                        />
                      ))
                    )}
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

          {sectionVisible('wake') ? (
            <section className="host-bot-settings-section" ref={setAnchor('wake')}>
              <h2 className="host-bot-settings-heading">wake</h2>
              <p className="host-bot-settings-desc">
                选择插件登记的 wake 插槽；入站只进下次醒来词，不走 channel steer
              </p>

              {settingVisible('wake') ? (
                <div className="host-bot-setting">
                  <div className="host-bot-setting-title">
                    <span className="host-bot-setting-category">{category}: </span>
                    wake
                  </div>
                  <div className="host-bot-setting-desc">
                    可多选。同一插槽可被多个助手同时绑定；入站各自追加到醒来词。
                  </div>
                  <div className="host-bot-setting-control host-bot-setting-checks">
                    {wakeSlotOptionsLoading ? (
                      <div className="host-bot-setting-desc">加载 wake…</div>
                    ) : wakeSlotOptions.length === 0 ? (
                      <div className="host-bot-setting-desc">
                        {wakeSlotOptionsError ||
                          '暂无 wake 插槽。插槽由 IM 插件登记；在该助手设置的「商店」页签安装 IM 插件。没有配置插件商店时无法安装 IM 插件'}
                      </div>
                    ) : (
                      wakeSlotOptions.map((opt) => (
                        <Checkbox
                          key={opt.value}
                          id={'hostBotEditWake-' + opt.value}
                          label={
                            opt.occupiedBy
                              ? `${opt.label}（另有：${opt.occupiedBy}）`
                              : opt.label
                          }
                          checked={wakeSelected.has(opt.value)}
                          disabled={saving}
                          onChange={() => toggleWakeSlot(opt.value)}
                        />
                      ))
                    )}
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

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
                    可选的模型服务商来自「模型设置」（或 llm 插件）；不选择时使用网关默认模型（数据库默认或环境变量 LLM_*）。Realtime 协议同时用于通话与快速模式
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
          {modelTab ? <ModelSettingsPanel /> : null}
          {botId && !modelTab ? (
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
