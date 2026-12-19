import { useCallback, useEffect, useState } from 'react'
import { archiveSession, restoreSession } from '@/features/chat/sessionListApi'
import {
  archivedSessionLabel,
  forgetArchivedSession,
  listArchivedSessions,
  rememberArchivedSession,
  subscribeArchivedSessions,
  type ArchivedSessionEntry,
} from '@/features/chat/sessionArchiveStore'
import { Codicon, DS_ICON_MD, DS_ICON_SM, IconButton, useToast } from '@/shared/ui'
import {
  archivedRestoreButtonLabel,
  archivedRestoreFailureText,
  archivedSessionsEmptyHint,
  runArchiveSession,
  runRestoreSession,
} from './hostSessionArchiveModel'

/**
 * 聊天 composer 的「归档当前会话」入口：真实可达的归档动作，
 * 失败文案由 sessionListApi → sessionArchiveError 统一生成。
 */
export function HostSessionArchiveButton({
  sessionId,
  onArchived,
}: {
  sessionId: string
  onArchived?: (sessionId: string) => void
}) {
  const toast = useToast()
  const [busy, setBusy] = useState(false)

  const archive = useCallback(async () => {
    if (busy) return
    setBusy(true)
    try {
      await runArchiveSession(sessionId, '', {
        archive: archiveSession,
        restore: restoreSession,
        remember: (entry) => rememberArchivedSession(entry.id, entry.title),
        forget: forgetArchivedSession,
        notify: (kind, message) => {
          if (kind === 'error') toast.error(message)
          else toast.success(message)
        },
        onArchived,
      })
    } finally {
      setBusy(false)
    }
  }, [busy, onArchived, sessionId, toast])

  return (
    <button
      type="button"
      className="host-session-archive-btn"
      disabled={busy || !String(sessionId || '').trim()}
      aria-label="归档当前会话"
      title="归档当前会话（可在左栏「已归档」恢复）"
      onClick={() => void archive()}
    >
      <Codicon name="archive" size={DS_ICON_SM} />
      <span>归档</span>
    </button>
  )
}

/** 左栏底部「已归档」入口：弹出归档箱列表并逐个恢复会话。 */
export function HostArchivedSessionsButton({
  onRestored,
}: {
  onRestored?: (sessionId: string) => void
}) {
  const toast = useToast()
  const [entries, setEntries] = useState<ArchivedSessionEntry[]>(() => listArchivedSessions())
  const [open, setOpen] = useState(false)
  const [busyId, setBusyId] = useState('')
  const [failedId, setFailedId] = useState('')
  const [failedMessage, setFailedMessage] = useState('')

  useEffect(
    () => subscribeArchivedSessions(() => setEntries(listArchivedSessions())),
    [],
  )

  const restore = useCallback(
    async (sessionId: string) => {
      if (busyId) return
      setBusyId(sessionId)
      setFailedId('')
      setFailedMessage('')
      let failure = ''
      try {
        const ok = await runRestoreSession(sessionId, {
          archive: archiveSession,
          restore: restoreSession,
          remember: (entry) => rememberArchivedSession(entry.id, entry.title),
          forget: forgetArchivedSession,
          notify: (kind, message) => {
            if (kind === 'error') {
              failure = message
              toast.error(message)
            } else {
              toast.success(message)
            }
          },
          onRestored,
        })
        if (ok) {
          setOpen(false)
        } else {
          setFailedId(sessionId)
          setFailedMessage(archivedRestoreFailureText(failure))
        }
      } finally {
        setBusyId('')
      }
    },
    [busyId, onRestored, toast],
  )

  const count = entries.length
  return (
    <div className="host-archived-anchor">
      <IconButton
        className="host-sidebar-foot-btn"
        label={count ? `已归档会话（${count}）` : '已归档会话（空）— 点击查看说明'}
        title={count ? `已归档会话（${count}）：点击查看并恢复` : '暂无已归档会话：在聊天输入框旁点击「归档」后可在此恢复'}
        tooltipPlacement="right"
        onClick={() => setOpen((v) => !v)}
      >
        <Codicon name="archive" size={DS_ICON_MD} />
      </IconButton>
      {open ? (
        <div className="host-archived-popover" role="dialog" aria-label="已归档会话">
          <div className="host-archived-popover-title">已归档会话</div>
          {count ? (
            entries.map((entry) => {
              const failed = failedId === entry.id
              return (
                <div className="host-archived-item" key={entry.id}>
                  <div className="host-archived-row">
                    <span className="host-archived-row-title" title={archivedSessionLabel(entry)}>
                      {archivedSessionLabel(entry)}
                    </span>
                    <button
                      type="button"
                      className="host-archived-restore-btn"
                      disabled={busyId === entry.id}
                      onClick={() => void restore(entry.id)}
                    >
                      <Codicon name={failed ? 'refresh' : 'history'} size={DS_ICON_SM} />
                      {archivedRestoreButtonLabel(failed)}
                    </button>
                  </div>
                  {failed ? (
                    <div className="host-archived-row-error" role="alert">
                      {failedMessage}
                    </div>
                  ) : null}
                </div>
              )
            })
          ) : (
            <div className="host-archived-empty" role="status">
              {archivedSessionsEmptyHint()}
            </div>
          )}
        </div>
      ) : null}
    </div>
  )
}
