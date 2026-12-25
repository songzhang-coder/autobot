/** 助手设置「工作环境」分区与弹窗内添加本机/云桌面（P50-B 从 HostBotSettingsModal 抽出）。 */
import { useState, useSyncExternalStore } from 'react'
import { Combobox } from '@/shared/ui'
import { getCloudDesktopEnabled, subscribeCurrentAuthUser } from '@/shared/authRuntime'
import {
  createAccountCloudTerminal,
  createAccountLocalTerminal,
  createCloudTerminal,
  createLocalTerminal,
} from '@/features/plugin-center/plugin-sdk'
import { hostWorkspaceAddFailureText } from './hostWorkspaceAddFailureText'
import {
  detectRuntimePlatform,
  fetchRuntimeArtifactStatus,
  runtimeArtifactReadinessText,
} from '@/features/plugin-center/runtimeArtifactStatus'

export type HostBotWorkspaceOption = { value: string; label: string }

export type HostBotWorkspaceSectionProps = {
  mode: 'create' | 'edit'
  /** 已有助手时按助手作用域签发安装票/云桌面；新建助手尚无归属时走账号级旧入口。 */
  botId?: string
  category: string
  saving: boolean
  migrating: boolean
  workspaceDevice: string
  currentWorkspaceDevice: string
  currentWorkspaceLabel: string
  workspaceOptions: HostBotWorkspaceOption[]
  workspaceOptionsLoading: boolean
  workspaceOptionsError: string
  settingVisible: (id: string) => boolean
  anchorRef: (el: HTMLElement | null) => void
  onWorkspaceDeviceChange: (value: string) => void
  onMigrateWorkspace?: () => void
  onRefreshWorkspaces?: () => Promise<unknown>
}

export function HostBotWorkspaceSection({
  mode,
  botId = '',
  category,
  saving,
  migrating,
  workspaceDevice,
  currentWorkspaceDevice,
  currentWorkspaceLabel,
  workspaceOptions,
  workspaceOptionsLoading,
  workspaceOptionsError,
  settingVisible,
  anchorRef,
  onWorkspaceDeviceChange,
  onMigrateWorkspace,
  onRefreshWorkspaces,
}: HostBotWorkspaceSectionProps) {
  // 新建助手且还没有可用环境时，允许直接在这里添加本机或云桌面：
  // 远控设置在已有助手里，第一个助手创建前没有入口。
  const [addingEnv, setAddingEnv] = useState(false)
  const cloudDesktopEnabled = useSyncExternalStore(subscribeCurrentAuthUser, getCloudDesktopEnabled)
  const [addEnvError, setAddEnvError] = useState('')
  const [installCmds, setInstallCmds] = useState<{ label: string; cmd: string }[] | null>(null)
  const bot = String(botId || '').trim()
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
      const res = bot ? await createLocalTerminal(bot) : await createAccountLocalTerminal()
      setInstallCmds([
        { label: 'Windows', cmd: res.installCmds.windows },
        { label: 'macOS', cmd: res.installCmds.mac },
        { label: 'Linux', cmd: res.installCmds.linux },
      ])
        } catch (err) {
      setAddEnvError(hostWorkspaceAddFailureText('local', err))
    } finally {
      setAddingEnv(false)
    }
  }
  const addCloudEnv = async () => {
    setAddingEnv(true)
    setAddEnvError('')
    try {
      if (bot) await createCloudTerminal(bot, 'ubuntu')
      else await createAccountCloudTerminal('ubuntu')
      await onRefreshWorkspaces?.()
    } catch (err) {
      setAddEnvError(hostWorkspaceAddFailureText('cloud', err))
    } finally {
      setAddingEnv(false)
    }
  }
  return (
    <section className="host-bot-settings-section" ref={anchorRef}>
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
                  ? cloudDesktopEnabled
                    ? '暂无可用环境。用下方的「添加本机」或「新建 Ubuntu 云桌面」添加'
                    : '暂无可用环境。用下方的「添加本机」添加，并在目标机执行安装命令'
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
                {cloudDesktopEnabled
                  ? '还没有可用的工作环境。添加本机并在目标机执行安装命令，或新建云桌面（需要 Docker）；上线后点「刷新」再选择。'
                  : '还没有可用的工作环境。点「添加本机」复制安装命令并在目标机执行，上线后点「刷新」再选择。'}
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
                {cloudDesktopEnabled ? (
                  <button
                    type="button"
                    className="host-bot-settings-btn"
                    disabled={addingEnv || saving}
                    onClick={() => void addCloudEnv()}
                  >
                    新建 Ubuntu 云桌面
                  </button>
                ) : null}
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
  )
}
