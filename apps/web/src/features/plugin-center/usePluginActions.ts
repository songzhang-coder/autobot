import { useCallback, useState } from 'react'
import { installPlugin, uninstallPlugin, updatePlugin, type BotScope, type PluginRow } from './api'
import { useConfirm } from './ConfirmDialog'
import { pluginsChanged, toast } from './plugin-sdk'
import type { PluginAction } from './pluginRules'
import { pluginActionFailureText } from './pluginActionFailureText'

const DONE_TOAST: Record<PluginAction, string> = {
  install: '已安装（新会话生效）',
  update: '已更新（新会话生效）',
  remove: '已删除（新会话生效）',
}

/**
 * 插件卡片操作执行器：安装、更新、卸载走平台接口；完成后通知宿主刷新贡献并回调刷新列表。
 * busyId 为正在执行操作的插件名，供按钮置灰。
 */
export function usePluginActions(
  scope: BotScope,
  onDone: (action: PluginAction, row: PluginRow) => Promise<void>,
) {
  const confirm = useConfirm()
  const [busyId, setBusyId] = useState('')

  const run = useCallback(
    async (action: PluginAction, row: PluginRow) => {
      if (action === 'remove') {
        const pending = row.dirty ? '目录里还有未提交的改动，会一并删除。' : row.ahead > 0 ? '还有待合并的提交，合并请求不受影响。' : ''
        const ok = await confirm({ title: '删除插件', message: `卸载 ${row.displayName || row.name}，并删除这个助手在本终端的插件目录？${pending}`, confirmLabel: '删除' })
        if (!ok) return
      }
      setBusyId(row.id)
      try {
        if (action === 'install') await installPlugin(row.name, scope)
        else if (action === 'update') await updatePlugin(row.name, scope)
        else await uninstallPlugin(row.name, scope)
        pluginsChanged()
        toast(DONE_TOAST[action], 'success')
        await onDone(action, row)
      } catch (err) {
        toast(pluginActionFailureText(action, err), 'error')
      } finally {
        setBusyId('')
      }
    },
    [confirm, onDone, scope],
  )

  return { run, busyId }
}
