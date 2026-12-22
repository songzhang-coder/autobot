import type { ReactNode } from 'react'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Button } from '@/shared/ui'
import {
  beginPermissionResponse,
  canRespondPermission,
  classifyPermissionRisk,
  initialApprovalState,
  permissionPhaseHint,
  permissionSummaryText,
  tickPermission,
  type PermissionApprovalState,
} from './permissionApproval'
import { permissionToolLabel, type HostPermissionRequest } from './hostPermission'

type HostPermissionDialogProps = {
  perm: HostPermissionRequest
  /** 注入当前时间（测试固定 now，避免真实时钟抖动）。 */
  now?: () => number
  onAllow: (updatedInput?: Record<string, unknown>) => void
  onDeny: () => void
  /** 到时限自动拒绝后回调（宿主据此关闭弹窗，不回传应答）。 */
  onTimeout?: () => void
}

/** Host 权限层：普通工具确认（O5d / R20：工具名、风险级别、脱敏摘要、超时与防重复提交）。 */
export function HostPermissionDialog({
  perm,
  now,
  onAllow,
  onDeny,
  onTimeout,
}: HostPermissionDialogProps) {
  const nowRef = useRef(now ?? Date.now)
  nowRef.current = now ?? Date.now
  const expiresAt = perm.expiresAt ?? null
  const idBase = useId()
  const titleId = `${idBase}-title`
  const descId = `${idBase}-desc`

  const [state, setState] = useState<PermissionApprovalState>(() =>
    initialApprovalState(perm.requestId, expiresAt, nowRef.current()),
  )
  const stateRef = useRef(state)
  stateRef.current = state
  const timeoutNotifiedRef = useRef(false)

  // 有 expiresAt 时每秒刷新剩余时间；到 0 进入超时并只回调一次。
  useEffect(() => {
    if (!expiresAt) return
    const timer = setInterval(() => {
      setState((prev) => tickPermission(prev, expiresAt, nowRef.current()))
    }, 1000)
    return () => clearInterval(timer)
  }, [expiresAt, perm.requestId])

  useEffect(() => {
    if (state.phase !== 'timeout' || timeoutNotifiedRef.current) return
    timeoutNotifiedRef.current = true
    onTimeout?.()
  }, [state.phase, onTimeout])

  const respond = useCallback(
    (behavior: 'allow' | 'deny') => {
      const { state: next, accepted } = beginPermissionResponse(stateRef.current, behavior)
      if (!accepted) return
      stateRef.current = next
      setState(next)
      if (behavior === 'allow') onAllow()
      else onDeny()
    },
    [onAllow, onDeny],
  )

  const risk = classifyPermissionRisk(perm.toolName, perm.input)
  const summary = permissionSummaryText(perm.toolName, perm.input)
  const locked = !canRespondPermission(state)

  return (
    <div
      className="host-perm-overlay"
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      aria-describedby={descId}
    >
      <div
        className="host-perm-card"
        data-perm-phase={state.phase}
        data-locked={locked ? 'true' : undefined}
      >
        <h3 id={titleId}>{'允许 ' + permissionToolLabel(perm.toolName) + '？'}</h3>
        <p className="host-perm-meta">
          <code className="host-perm-toolname">{perm.toolName || '工具'}</code>
        </p>
        <p
          className={'host-perm-risk host-perm-risk-' + risk.level}
          role="note"
          aria-label={'风险级别：' + risk.label}
        >
          {risk.label}
        </p>
        <p id={descId} className="host-perm-risk-hint">
          {risk.hint}
        </p>
        {summary ? (
          <pre className="host-perm-input" aria-label="参数摘要（已脱敏）">
            {summary}
          </pre>
        ) : null}
        <p
          className={'host-perm-status host-perm-status-' + state.phase}
          role="status"
          aria-live="polite"
          data-phase={state.phase}
        >
          {permissionPhaseHint(state)}
        </p>
        <div className="host-perm-actions">
          <Button
            variant="ghost"
            className="host-perm-deny"
            disabled={locked}
            aria-disabled={locked || undefined}
            onClick={() => respond('deny')}
          >
            拒绝
          </Button>
          <Button
            variant="ink"
            className="host-perm-allow"
            disabled={locked}
            aria-disabled={locked || undefined}
            onClick={() => respond('allow')}
          >
            允许
          </Button>
        </div>
      </div>
    </div>
  )
}

type HostAskCardProps = {
  title: string
  subtitle?: string
  description?: string
  detail?: string
  children?: ReactNode
}

/** 权限确认遮罩卡片（保留给其它 Host 询问场景）。 */
export function HostAskCard({
  title,
  subtitle,
  description,
  detail,
  children,
}: HostAskCardProps) {
  return (
    <div className="host-perm-overlay" role="dialog" aria-modal="true">
      <div className="host-perm-card">
        <h3>{title}</h3>
        {subtitle ? <p className="host-perm-tool">{subtitle}</p> : null}
        {description ? <p className="host-perm-desc">{description}</p> : null}
        {detail ? <pre className="host-perm-input">{detail}</pre> : null}
        <div className="host-perm-actions">{children}</div>
      </div>
    </div>
  )
}
