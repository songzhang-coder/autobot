import { useCallback, useEffect, useState } from 'react'
import { Button, Input, Select, TextArea, useToast } from '@/shared/ui'
import {
  fetchMyFeedback,
  submitFeedback,
  type FeedbackCategory,
  type FeedbackItem,
} from './helpApi'
import { feedbackFailureText } from './feedbackFailureText'

const CATEGORY_OPTIONS: { value: FeedbackCategory; label: string }[] = [
  { value: 'bug', label: '问题 / Bug' },
  { value: 'idea', label: '建议' },
  { value: 'other', label: '其它' },
]

function categoryLabel(value: string): string {
  return CATEGORY_OPTIONS.find((row) => row.value === value)?.label || value
}

export function HelpFeedbackForm() {
  const toast = useToast()
  const [category, setCategory] = useState<FeedbackCategory>('bug')
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [saving, setSaving] = useState(false)
  const [recent, setRecent] = useState<FeedbackItem[]>([])
  const [recentError, setRecentError] = useState('')

  const reloadRecent = useCallback(async () => {
    try {
      setRecent(await fetchMyFeedback())
      setRecentError('')
    } catch (err) {
      // 列表失败不影响提交，但要把原因和下一步显示出来，避免「最近提交」空白无解释。
      setRecentError(feedbackFailureText('list', err))
    }
  }, [])

  useEffect(() => {
    void reloadRecent()
  }, [reloadRecent])

  const onSubmit = useCallback(async () => {
    if (saving) return
    const nextTitle = title.trim()
    const nextBody = body.trim()
    if (!nextTitle || !nextBody) {
      toast.error('请填写标题和正文')
      return
    }
    setSaving(true)
    try {
      await submitFeedback({ category, title: nextTitle, body: nextBody })
      setTitle('')
      setBody('')
      toast.success('已提交反馈')
      await reloadRecent()
    } catch (err) {
      toast.error(feedbackFailureText('submit', err))
    } finally {
      setSaving(false)
    }
  }, [body, category, reloadRecent, saving, title, toast])

  return (
    <div className="host-help-feedback">
      <header className="host-help-feedback-head">
        <h2 className="host-help-feedback-title">提交反馈</h2>
        <p className="host-help-feedback-lead">描述问题或建议，提交后保存在本部署的数据库中。</p>
      </header>
      <div className="host-help-feedback-form">
        <div className="host-help-feedback-row">
          <Select
            label="类型"
            value={category}
            onChange={(ev) => setCategory(ev.target.value as FeedbackCategory)}
          >
            {CATEGORY_OPTIONS.map((row) => (
              <option key={row.value} value={row.value}>
                {row.label}
              </option>
            ))}
          </Select>
          <Input
            label="标题"
            value={title}
            onChange={(ev) => setTitle(ev.target.value)}
            maxLength={200}
            placeholder="一句话概括"
          />
        </div>
        <TextArea
          label="正文"
          className="host-help-feedback-body"
          value={body}
          onChange={(ev) => setBody(ev.target.value)}
          rows={14}
          maxLength={20000}
          placeholder="复现步骤、期望结果，或具体建议"
        />
        <div className="host-help-feedback-actions">
          <Button variant="primary" disabled={saving} onClick={() => void onSubmit()}>
            {saving ? '提交中…' : '提交反馈'}
          </Button>
        </div>
      </div>
      {recentError ? (
        <div className="host-help-feedback-recent-error" role="alert">
          <span>{recentError}</span>
          <Button variant="ghost" onClick={() => void reloadRecent()}>
            重试
          </Button>
        </div>
      ) : null}
      {recent.length ? (
        <div className="host-help-feedback-recent">
          <h3>最近提交</h3>
          <ul>
            {recent.map((row) => (
              <li key={row.id}>
                <span className="host-help-feedback-recent-cat">
                  {categoryLabel(row.category)}
                </span>
                <span className="host-help-feedback-recent-title">{row.title}</span>
                <time dateTime={row.createdAt}>
                  {row.createdAt.slice(0, 19).replace('T', ' ')}
                </time>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  )
}
