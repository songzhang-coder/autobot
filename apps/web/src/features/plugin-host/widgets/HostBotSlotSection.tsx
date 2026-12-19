import { Checkbox } from '@/shared/ui'

export type HostBotSlotOption = {
  value: string
  label: string
  /** 其他助手也绑了该插槽时的提示（可多绑）。 */
  occupiedBy?: string
}

export type HostBotSlotSectionProps = {
  kind: 'channel' | 'wake'
  visible: boolean
  settingVisible: boolean
  anchorRef: (el: HTMLElement | null) => void
  category: string
  options: HostBotSlotOption[]
  loading: boolean
  error: string
  selected: Set<string>
  disabled: boolean
  onToggle: (value: string) => void
}

const SLOT_COPY = {
  channel: {
    heading: 'channel',
    lead: '选择插件登记的 channel 插槽；入站消息会进本助手，Reply 从对应插槽回发',
    desc: '可多选。同一插槽可被多个助手同时绑定；入站会复制到每一份。',
    loading: '加载 channel…',
    empty:
      '暂无 channel 插槽。插槽由 IM 插件登记；在该助手设置的「商店」页签安装 IM 插件。没有配置插件商店时无法安装 IM 插件',
  },
  wake: {
    heading: 'wake',
    lead: '选择插件登记的 wake 插槽；入站只进下次醒来词，不走 channel steer',
    desc: '可多选。同一插槽可被多个助手同时绑定；入站各自追加到醒来词。',
    loading: '加载 wake…',
    empty:
      '暂无 wake 插槽。插槽由 IM 插件登记；在该助手设置的「商店」页签安装 IM 插件。没有配置插件商店时无法安装 IM 插件',
  },
} as const

/**
 * 助手设置里的 channel / wake 插槽多选段（P40-B 从 HostBotSettingsModal 抽出）。
 * 两段原本是几乎逐字重复的 JSX，只有文案与回调不同；抽成按 kind 取配置的组件后，
 * 弹窗只保留两次调用，新增插槽类型时只需改这里。
 */
export function HostBotSlotSection({
  kind,
  visible,
  settingVisible,
  anchorRef,
  category,
  options,
  loading,
  error,
  selected,
  disabled,
  onToggle,
}: HostBotSlotSectionProps) {
  if (!visible) return null
  const copy = SLOT_COPY[kind]
  const idPrefix = kind === 'channel' ? 'hostBotEditChannel-' : 'hostBotEditWake-'
  return (
    <section className="host-bot-settings-section" ref={anchorRef}>
      <h2 className="host-bot-settings-heading">{copy.heading}</h2>
      <p className="host-bot-settings-desc">{copy.lead}</p>

      {settingVisible ? (
        <div className="host-bot-setting">
          <div className="host-bot-setting-title">
            <span className="host-bot-setting-category">{category}: </span>
            {copy.heading}
          </div>
          <div className="host-bot-setting-desc">{copy.desc}</div>
          <div className="host-bot-setting-control host-bot-setting-checks">
            {loading ? (
              <div className="host-bot-setting-desc">{copy.loading}</div>
            ) : options.length === 0 ? (
              <div className="host-bot-setting-desc">{error || copy.empty}</div>
            ) : (
              options.map((opt) => (
                <Checkbox
                  key={opt.value}
                  id={idPrefix + opt.value}
                  label={opt.occupiedBy ? `${opt.label}（另有：${opt.occupiedBy}）` : opt.label}
                  checked={selected.has(opt.value)}
                  disabled={disabled}
                  onChange={() => onToggle(opt.value)}
                />
              ))
            )}
          </div>
        </div>
      ) : null}
    </section>
  )
}
