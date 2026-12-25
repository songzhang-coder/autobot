/** 助手设置弹窗的「模型」分区（P108-1 从 HostBotSettingsModal 抽出）。
 * 纯展示组件：无 hook、无提前 return，选项勾选集合由 props 计算。
 */
import { Checkbox, Combobox } from '@/shared/ui'
import { toggleId } from './botSettingsModel'
import {
  settingsModelCopy,
  type HostBotChannelSlotOption,
  type HostBotModelOption,
} from './botSettingsModalModel'

type HostBotModelSectionProps = {
  visible: boolean
  settingVisible: (id: string) => boolean
  anchorRef: (el: HTMLElement | null) => void
  category: string
  saving: boolean
  fastMode: boolean
  onFastModeChange: (value: boolean) => void
  modelProviderId: string
  modelOptions: HostBotModelOption[]
  modelOptionsLoading: boolean
  modelOptionsError: string
  onModelProviderIdChange: (value: string) => void
  subtaskModelProviderIds: string[]
  onSubtaskModelProviderIdsChange: (value: string[]) => void
  llmSlot: string
  llmSlotOptions: HostBotChannelSlotOption[]
  llmSlotOptionsLoading: boolean
  llmSlotOptionsError: string
  onLlmSlotChange: (value: string) => void
  subtaskLlmSlots: string[]
  onSubtaskLlmSlotsChange: (value: string[]) => void
}

export function HostBotModelSection({
  visible,
  settingVisible,
  anchorRef,
  category,
  saving,
  fastMode,
  onFastModeChange,
  modelProviderId,
  modelOptions,
  modelOptionsLoading,
  modelOptionsError,
  onModelProviderIdChange,
  subtaskModelProviderIds,
  onSubtaskModelProviderIdsChange,
  llmSlot,
  llmSlotOptions,
  llmSlotOptionsLoading,
  llmSlotOptionsError,
  onLlmSlotChange,
  subtaskLlmSlots,
  onSubtaskLlmSlotsChange,
}: HostBotModelSectionProps) {
  if (!visible) return null
  const subtaskSelected = new Set(subtaskModelProviderIds)
  const subtaskLlmSelected = new Set(subtaskLlmSlots)
  const toggleSubtaskModel = (id: string) =>
    onSubtaskModelProviderIdsChange(toggleId(subtaskModelProviderIds, id))
  const toggleSubtaskLlmSlot = (id: string) =>
    onSubtaskLlmSlotsChange(toggleId(subtaskLlmSlots, id))
  const modelCopy = settingsModelCopy(modelOptionsLoading, modelOptionsError, '加载模型…', '选择模型服务')
  const llmSlotCopy = settingsModelCopy(
    llmSlotOptionsLoading,
    llmSlotOptionsError,
    '加载模型插槽…',
    '选择模型插槽',
  )

  return (
    <section className="host-bot-settings-section" ref={anchorRef}>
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
              placeholder={modelCopy.placeholder}
              emptyText={modelCopy.empty}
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
              <div className="host-bot-setting-desc">{modelCopy.empty}</div>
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
              placeholder={llmSlotCopy.placeholder}
              emptyText={llmSlotCopy.empty}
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
              <div className="host-bot-setting-desc">{llmSlotCopy.empty}</div>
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
  )
}
