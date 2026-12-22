import { useCallback, useEffect, useState } from 'react'
import { Button } from '@/shared/ui'
import { listNodeAudit, type NodeAuditRow } from './api'
import {
  AUDIT_EVENT_OPTIONS,
  auditDetailText,
  auditEventLabel,
  auditNextBeforeId,
  userFacingNodeError,
} from './nodeModel'

const PAGE_SIZE = 50

/** 节点审计：事件类型过滤 + id DESC 分页（下一页用 nextBeforeId 作为 beforeId）。 */
export function NodeAuditList({ nodeRef }: { nodeRef: string }) {
  const [rows, setRows] = useState<NodeAuditRow[]>([])
  const [eventType, setEventType] = useState('')
  const [nextBeforeId, setNextBeforeId] = useState(0)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  const load = useCallback(
    async (beforeId: number, append: boolean, filter: string) => {
      setLoading(true)
      setError('')
      try {
        const page = await listNodeAudit(nodeRef, {
          limit: PAGE_SIZE,
          beforeId,
          eventType: filter,
        })
        setRows((prev) => (append ? [...prev, ...page.items] : page.items))
        setNextBeforeId(auditNextBeforeId(page))
      } catch (err) {
        setError(userFacingNodeError(err))
      } finally {
        setLoading(false)
      }
    },
    [nodeRef],
  )

  useEffect(() => {
    void load(0, false, eventType)
  }, [load, eventType])

  return (
    <section className="v2n-audit" aria-label="节点审计">
      <header className="v2n-audit-head">
        <label className="v2n-field">
          <span>事件类型</span>
          <select
            value={eventType}
            onChange={(event) => {
              setEventType(event.target.value)
              setNextBeforeId(0)
            }}
          >
            {AUDIT_EVENT_OPTIONS.map((option) => (
              <option key={option.value || 'all'} value={option.value}>
                {option.label}
              </option>
            ))}
          </select>
        </label>
        <Button size="sm" onClick={() => void load(0, false, eventType)} loading={loading}>
          刷新
        </Button>
      </header>
      {error ? (
        <p className="v2n-error" role="alert">
          {error}
        </p>
      ) : null}
      {rows.length === 0 && !loading ? (
        <p className="v2n-hint">还没有审计记录：节点上线、模型配置下发、调试提示都会记一条。</p>
      ) : (
        <ul className="v2n-audit-list">
          {rows.map((row) => (
            <li key={row.id} className="v2n-audit-row">
              <span className="v2n-audit-id">#{row.id}</span>
              <span className="v2n-audit-type">{auditEventLabel(row.eventType)}</span>
              <time className="v2n-audit-time">{row.createdAt}</time>
              <code className="v2n-audit-detail">{auditDetailText(row.detail)}</code>
            </li>
          ))}
        </ul>
      )}
      {nextBeforeId > 0 ? (
        <Button size="sm" onClick={() => void load(nextBeforeId, true, eventType)} loading={loading}>
          加载更早的 50 条
        </Button>
      ) : null}
    </section>
  )
}
