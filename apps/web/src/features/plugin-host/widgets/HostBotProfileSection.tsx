/** 助手设置「资料」分区（P50-B 从 HostBotSettingsModal 抽出）。 */
import { useRef, type ChangeEvent, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { HostBotAvatar, readAvatarFile } from './HostBotAvatar'

export type HostBotProfileSectionProps = {
  mode: 'create' | 'edit'
  category: string
  saving: boolean
  title: string
  avatarUrl: string
  currentWorkspaceLabel: string
  currentWorkspaceDevice: string
  settingVisible: (id: string) => boolean
  anchorRef: (el: HTMLElement | null) => void
  onTitleChange: (value: string) => void
  onSubmit: () => void
  onAvatarChange: (dataUrl: string) => void
  onAvatarClear: () => void
  onAvatarPickError: (message: string) => void
}

export function HostBotProfileSection({
  mode,
  category,
  saving,
  title,
  avatarUrl,
  currentWorkspaceLabel,
  currentWorkspaceDevice,
  settingVisible,
  anchorRef,
  onTitleChange,
  onSubmit,
  onAvatarChange,
  onAvatarClear,
  onAvatarPickError,
}: HostBotProfileSectionProps) {
  const avatarInputRef = useRef<HTMLInputElement | null>(null)
  const pickAvatar = () => avatarInputRef.current?.click()
  return (
    <section className="host-bot-settings-section" ref={anchorRef}>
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
  )
}
