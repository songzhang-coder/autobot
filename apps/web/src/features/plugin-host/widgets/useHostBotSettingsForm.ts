/**
 * 助手设置表单字段状态（P104-2 从 HostBotList 抽出）：
 * 一组表单字段 + 整表回填/清空，供容器 hook 与设置弹窗共用，减少容器内分散的 setState。
 */
import { useCallback, useState } from 'react'
import type { HostBotFormValues } from './hostBotSettingsForm'

/** 空表单（每次返回新对象与新数组，避免调用方共享可变引用）。 */
export function emptyHostBotFormFields(): HostBotFormValues {
  return {
    title: '',
    duty: '',
    avatar: '',
    modelProviderId: '',
    subtaskModelProviderIds: [],
    llmSlot: '',
    subtaskLlmSlots: [],
    fastMode: false,
    channelSlots: [],
    wakeSlots: [],
    workspaceDevice: '',
    currentWorkspaceDevice: '',
    currentWorkspaceLabel: '',
  }
}

export function useHostBotSettingsForm() {
  const [fields, setFields] = useState<HostBotFormValues>(emptyHostBotFormFields)
  const resetFields = useCallback(() => {
    setFields(emptyHostBotFormFields())
  }, [])
  return { fields, setFields, resetFields }
}
