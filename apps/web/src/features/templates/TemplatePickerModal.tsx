import { useCallback, useEffect, useState } from 'react'
import { Button, EmptyState, LoadingState, Modal } from '@/shared/ui'
import { fetchBotTemplates, type BotTemplate } from './botTemplatesApi'
import {
  templateCategoryLabel,
  templateExecConfigHints,
  templateLoadFailureText,
  toolRequirementText,
  wakeCronSummary,
} from './templateModel'
import './templates.css'

export type TemplatePickerModalProps = {
  open: boolean
  onClose: () => void
  /** 用户确认模板：父级关闭弹窗并把名称/岗位职责预填到新建助手表单。 */
  onPick: (template: BotTemplate) => void
}

/**
 * 「从模板开始」弹窗：列出 GET /api/bot-templates 返回的内置模板与能力边界。
 * 只做展示与选择：不伪造 wakeCron/工具控件，这些项用说明文字展开。
 */
export function TemplatePickerModal({ open, onClose, onPick }: TemplatePickerModalProps) {
  const [templates, setTemplates] = useState<BotTemplate[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [selectedId, setSelectedId] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const rows = await fetchBotTemplates()
      setTemplates(rows)
      setSelectedId((prev) => (prev && rows.some((row) => row.id === prev) ? prev : ''))
    } catch (err) {
      setTemplates([])
      setSelectedId('')
      setError(templateLoadFailureText(err))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!open) return
    void load()
  }, [open, load])

  useEffect(() => {
    if (!open) setSelectedId('')
  }, [open])

  const selected = templates.find((row) => row.id === selectedId) || null
  const selectedHints = selected ? templateExecConfigHints(selected) : []

  const footer = (
    <div className="tpl-picker-actions">
      <Button variant="ghost" onClick={onClose}>
        取消
      </Button>
      <Button
        variant="primary"
        disabled={!selected || loading}
        onClick={() => {
          if (selected) onPick(selected)
        }}
      >
        用此模板新建助手
      </Button>
    </div>
  )

  return (
    <Modal
      open={open}
      title="从模板开始"
      meta="选择一个内置场景模板，预填新建助手的名称与岗位职责；其余字段以说明文字展示。"
      size="xl"
      onClose={onClose}
      footer={footer}
      bodyClassName="tpl-picker-body"
    >
      {loading ? (
        <LoadingState label="正在加载模板…" />
      ) : error ? (
        <div className="tpl-picker-error" role="alert">
          <span>{error}</span>
          <Button variant="ghost" onClick={() => void load()}>
            重试
          </Button>
        </div>
      ) : templates.length === 0 ? (
        <EmptyState variant="panel">
          暂无可用模板：请确认网关版本已包含内置模板（GET /api/bot-templates），然后重试。
        </EmptyState>
      ) : (
        <div className="tpl-picker">
          <ul className="tpl-picker-list" aria-label="内置模板">
            {templates.map((tpl) => {
              const active = tpl.id === selectedId
              return (
                <li key={tpl.id}>
                  <button
                    type="button"
                    className={'tpl-card' + (active ? ' is-active' : '')}
                    aria-pressed={active}
                    onClick={() => setSelectedId(tpl.id)}
                  >
                    <span className="tpl-card-head">
                      <span className="tpl-card-name">{tpl.name}</span>
                      <span className="tpl-card-category">{templateCategoryLabel(tpl.category)}</span>
                    </span>
                    <span className="tpl-card-desc">{tpl.desc}</span>
                    <span className="tpl-card-facts">
                      建议周期：{wakeCronSummary(tpl.wakeCron).join('；') || '无'}
                    </span>
                    <span className="tpl-card-facts">
                      工具前提：{tpl.tools.map(toolRequirementText).join('；') || '无'}
                    </span>
                  </button>
                </li>
              )
            })}
          </ul>
          {selected ? (
            <div className="tpl-detail" aria-label="模板详情">
              <h3 className="tpl-detail-title">{selected.name}</h3>
              <p className="tpl-detail-desc">{selected.desc}</p>

              <section className="tpl-detail-section">
                <h4>岗位要求（会写入「岗位职责」）</h4>
                <ul>
                  {selected.promptSkills.map((skill) => (
                    <li key={skill}>{skill}</li>
                  ))}
                </ul>
              </section>

              <section className="tpl-detail-section">
                <h4>周期唤醒（wakeCron，说明文字）</h4>
                {selected.wakeCron.length ? (
                  <ul>
                    {selected.wakeCron.map((entry) => (
                      <li key={entry.id || entry.expr}>
                        {wakeCronSummary([entry])[0]}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p>无建议周期。</p>
                )}
                <p className="tpl-detail-note">
                  当前新建表单没有周期唤醒输入框，不会伪造控件；创建后请用 PATCH /api/bots/&#123;id&#125; 的
                  wakeCron 设置，或绑定唤醒插槽。
                </p>
              </section>

              <section className="tpl-detail-section">
                <h4>工具前提（对照 v2 runtime）</h4>
                <ul>
                  {selected.tools.map((tool) => (
                    <li key={tool.name}>
                      <strong>{toolRequirementText(tool)}</strong>
                      {tool.note ? ` — ${tool.note}` : ''}
                    </li>
                  ))}
                </ul>
                {selectedHints.length ? (
                  <div className="tpl-detail-config">
                    <div className="tpl-detail-note">需要配置时参考：</div>
                    {selectedHints.map((hint) => (
                      <code key={hint}>{hint}</code>
                    ))}
                  </div>
                ) : null}
              </section>

              {selected.memoryHints.length ? (
                <section className="tpl-detail-section">
                  <h4>记忆提示（不会自动写入）</h4>
                  <ul>
                    {selected.memoryHints.map((hint) => (
                      <li key={hint}>{hint}</li>
                    ))}
                  </ul>
                </section>
              ) : null}

              {selected.boundaries.length ? (
                <section className="tpl-detail-section is-warn">
                  <h4>能力边界</h4>
                  <ul>
                    {selected.boundaries.map((boundary) => (
                      <li key={boundary}>{boundary}</li>
                    ))}
                  </ul>
                </section>
              ) : null}

              {selected.previewSample ? (
                <section className="tpl-detail-section">
                  <h4>输出示例</h4>
                  <pre className="tpl-detail-sample">{selected.previewSample}</pre>
                </section>
              ) : null}

              {selected.createHints.length ? (
                <section className="tpl-detail-section">
                  <h4>创建说明</h4>
                  <ul>
                    {selected.createHints.map((hint) => (
                      <li key={hint}>{hint}</li>
                    ))}
                  </ul>
                </section>
              ) : null}
            </div>
          ) : (
            <div className="tpl-detail tpl-detail-empty">选择左侧模板查看岗位要求、工具前提与能力边界。</div>
          )}
        </div>
      )}
    </Modal>
  )
}
