/** 助手设置弹窗底部操作栏（P108-1 从 HostBotSettingsModal 抽出）。纯展示，无 hook。 */
import { Button } from '@/shared/ui'
import { settingsSubmitDisabled } from './botSettingsModel'
import type { HostBotModalMode } from './botSettingsModalModel'

type HostBotSettingsFooterProps = {
  mode: HostBotModalMode
  saving: boolean
  migrating: boolean
  workspaceDevice: string
  workspaceOptionsLoading: boolean
  workspaceOptionCount: number
  onClose: () => void
  onSubmit: () => void
}

export function HostBotSettingsFooter({
  mode,
  saving,
  migrating,
  workspaceDevice,
  workspaceOptionsLoading,
  workspaceOptionCount,
  onClose,
  onSubmit,
}: HostBotSettingsFooterProps) {
  const submitLabel = saving
    ? mode === 'create'
      ? '创建中…'
      : '保存中…'
    : mode === 'create'
      ? '创建'
      : '保存'
  return (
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
            workspaceOptionCount,
          )
        }
        onClick={onSubmit}
      >
        {submitLabel}
      </Button>
    </div>
  )
}
