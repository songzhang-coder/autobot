/**
 * 助手设置弹窗的选项加载器（P104-2 从 HostBotList 抽出）：
 * 工作环境 / 模型服务商 / 通道插槽 / 唤醒插槽四组选项的行列与加载态，拉新后按现网目录收口已勾选 id。
 */
import { useCallback, useState } from 'react'
import type { BotListItem } from '../botListApi'
import { fetchAccountTerminals, fetchHostTerminals } from '../hostTerminalsApi'
import type { HostTerminalRow } from '../hostTerminalsApi'
import { botOptionFailureText } from './botOptionFailureText'
import {
  loadChannelSlotOptions,
  loadLlmSlotOptions,
  loadModelProviderOptions,
  loadWakeSlotOptions,
} from './hostBotListOptions'
import {
  keepValidLlmSlot,
  keepValidModelProviderId,
  keepValidOptionIds,
  workspaceOptionsFromTerminals,
} from './hostBotListState'
import type { HostBotFormValues } from './hostBotSettingsForm'
import type {
  HostBotChannelSlotOption,
  HostBotModelOption,
  HostBotWorkspaceOption,
} from './HostBotSettingsModal'

type SetHostBotFormFields = (
  updater: (prev: HostBotFormValues) => HostBotFormValues,
) => void

export function useHostBotOptions(bots: BotListItem[], setFields: SetHostBotFormFields) {
  const [workspaceOptions, setWorkspaceOptions] = useState<HostBotWorkspaceOption[]>([])
  const [workspaceOptionsError, setWorkspaceOptionsError] = useState('')
  const [workspaceOptionsLoading, setWorkspaceOptionsLoading] = useState(false)
  const [terminalsById, setTerminalsById] = useState<Record<string, HostTerminalRow>>({})
  const [modelOptions, setModelOptions] = useState<HostBotModelOption[]>([])
  const [modelOptionsError, setModelOptionsError] = useState('')
  const [modelOptionsLoading, setModelOptionsLoading] = useState(false)
  const [channelSlotOptions, setChannelSlotOptions] = useState<HostBotChannelSlotOption[]>([])
  const [channelSlotOptionsError, setChannelSlotOptionsError] = useState('')
  const [channelSlotOptionsLoading, setChannelSlotOptionsLoading] = useState(false)
  const [wakeSlotOptions, setWakeSlotOptions] = useState<HostBotChannelSlotOption[]>([])
  const [wakeSlotOptionsError, setWakeSlotOptionsError] = useState('')
  const [wakeSlotOptionsLoading, setWakeSlotOptionsLoading] = useState(false)
  const [llmSlotOptions, setLlmSlotOptions] = useState<HostBotChannelSlotOption[]>([])
  const [llmSlotOptionsError, setLlmSlotOptionsError] = useState('')
  const [llmSlotOptionsLoading, setLlmSlotOptionsLoading] = useState(false)

    const resetTerminals = useCallback(() => {
    setTerminalsById({})
  }, [])

  /** 带助手 id 时只列这个助手名下的终端；新建助手尚无归属时走账号级旧入口。 */
  const loadWorkspaceOptions = useCallback(async (botId?: string): Promise<HostBotWorkspaceOption[]> => {
    setWorkspaceOptionsLoading(true)
    setWorkspaceOptionsError('')
    try {
      const id = String(botId || '').trim()
      const { terminals } = id ? await fetchHostTerminals(id) : await fetchAccountTerminals()
      const { terminalsById: byId, options } = workspaceOptionsFromTerminals(terminals)
      setTerminalsById(byId)
      setWorkspaceOptions(options)
      return options
    } catch (error) {
      setTerminalsById({})
      setWorkspaceOptions([])
      setWorkspaceOptionsError(botOptionFailureText('workspace', error))
      return []
    } finally {
      setWorkspaceOptionsLoading(false)
    }
  }, [])

  const refreshModelOptions = useCallback(async (sessionId?: string) => {
    setModelOptionsLoading(true)
    try {
      const rows = await loadModelProviderOptions(sessionId)
      setModelOptions(rows)
      setModelOptionsError('')
      // LLM Switch 重建服务商后旧 id 会失效；勾选态里看不见，保存时却会带上，这里按现网目录收口。
      setFields((prev) => ({
        ...prev,
        subtaskModelProviderIds: keepValidOptionIds(prev.subtaskModelProviderIds, rows),
        modelProviderId: keepValidModelProviderId(prev.modelProviderId, rows),
      }))
    } catch (error) {
      setModelOptions([])
      setModelOptionsError(botOptionFailureText('model', error))
    } finally {
      setModelOptionsLoading(false)
    }
  }, [setFields])

  const refreshChannelSlotOptions = useCallback(
    async (sessionId?: string, currentBotId = '') => {
      setChannelSlotOptionsLoading(true)
      try {
        const rows = await loadChannelSlotOptions(bots, currentBotId, sessionId)
        setChannelSlotOptions(rows)
        setChannelSlotOptionsError('')
        setFields((prev) => ({
          ...prev,
          channelSlots: keepValidOptionIds(prev.channelSlots, rows),
        }))
      } catch (error) {
        setChannelSlotOptions([])
        setChannelSlotOptionsError(botOptionFailureText('channel', error))
      } finally {
        setChannelSlotOptionsLoading(false)
      }
    },
    [bots, setFields],
  )

  const refreshWakeSlotOptions = useCallback(
    async (sessionId?: string, currentBotId = '') => {
      setWakeSlotOptionsLoading(true)
      try {
        const rows = await loadWakeSlotOptions(bots, currentBotId, sessionId)
        setWakeSlotOptions(rows)
        setWakeSlotOptionsError('')
        setFields((prev) => ({
          ...prev,
          wakeSlots: keepValidOptionIds(prev.wakeSlots, rows),
        }))
      } catch (error) {
        setWakeSlotOptions([])
        setWakeSlotOptionsError(botOptionFailureText('wake', error))
      } finally {
        setWakeSlotOptionsLoading(false)
      }
    },
    [bots, setFields],
  )

  const refreshLlmSlotOptions = useCallback(
    async (sessionId?: string, currentBotId = '') => {
      setLlmSlotOptionsLoading(true)
      try {
        const rows = await loadLlmSlotOptions(bots, currentBotId, sessionId)
        setLlmSlotOptions(rows)
        setLlmSlotOptionsError('')
        setFields((prev) => ({
          ...prev,
          llmSlot: keepValidLlmSlot(prev.llmSlot, rows),
          subtaskLlmSlots: keepValidOptionIds(prev.subtaskLlmSlots, rows),
        }))
      } catch (error) {
        setLlmSlotOptions([])
        setLlmSlotOptionsError(botOptionFailureText('model', error))
      } finally {
        setLlmSlotOptionsLoading(false)
      }
    },
    [bots, setFields],
  )

  return {
    workspaceOptions,
    workspaceOptionsError,
    workspaceOptionsLoading,
        terminalsById,
    resetTerminals,
    loadWorkspaceOptions,
    modelOptions,
    modelOptionsError,
    modelOptionsLoading,
    refreshModelOptions,
    channelSlotOptions,
    channelSlotOptionsError,
    channelSlotOptionsLoading,
    refreshChannelSlotOptions,
    wakeSlotOptions,
    wakeSlotOptionsError,
    wakeSlotOptionsLoading,
    refreshWakeSlotOptions,
    llmSlotOptions,
    llmSlotOptionsError,
    llmSlotOptionsLoading,
    refreshLlmSlotOptions,
  }
}
