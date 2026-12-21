/**
 * 用户气泡里的 @workspace 附件：图片直接显示，其它文件用文件卡片。
 * 路径按工作区根读取；根上没有时再按会话目录读。
 */
import { Fragment, useEffect, useMemo, useState, type ReactNode } from 'react'
import { BotImFileCard } from '@/features/plugin-host/bot-timeline/botImFileCard'
import { workspaceMentionMediaFailureText } from './workspaceMentionMediaFailureText'
import { workspaceOps } from '@/features/plugin-host/workspaceBridge'
import {
  splitWorkspaceMentions,
  type WorkspaceMention,
} from './workspaceMentions'

function rawReason(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error || '').trim()
}

function useWorkspaceMentionUrl(sessionId: string, path: string, enabled: boolean) {
  const [url, setUrl] = useState('')
  const [failed, setFailed] = useState(false)
  const [reason, setReason] = useState('')
  useEffect(() => {
    const sid = sessionId.trim()
    const rel = path.trim()
    if (!enabled || !sid || !rel) {
      setUrl('')
      setFailed(false)
      setReason('')
      return
    }
    let alive = true
    let objectUrl = ''
    setUrl('')
    setFailed(false)
    setReason('')
    const scopes = [
      { sessionId: sid, cwd: '.' },
      { sessionId: sid, cwd: '' },
    ]
    void (async () => {
      for (const scope of scopes) {
        try {
          const res = await workspaceOps.readBlob({ path: rel }, scope)
          if (!alive) return
          const mime = String(res.mime || 'application/octet-stream')
          objectUrl = URL.createObjectURL(new Blob([res.data], { type: mime }))
          if (!alive) {
            URL.revokeObjectURL(objectUrl)
            objectUrl = ''
            return
          }
          setUrl(objectUrl)
          return
        } catch (error) {
          if (alive) setReason(rawReason(error))
          continue
        }
      }
      if (alive) setFailed(true)
    })()
    return () => {
      alive = false
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    }
  }, [enabled, path, sessionId])
  return { url, failed, reason }
}

function MentionMedia({ sessionId, file }: { sessionId: string; file: WorkspaceMention }) {
  const visual = file.kind === 'image' || file.kind === 'video' || file.kind === 'audio'
  const { url, failed, reason } = useWorkspaceMentionUrl(sessionId, file.path, visual)
  if (!visual) return <BotImFileCard path={file.path} name={file.name} />
  if (failed) {
    return (
      <div className="workspace-mention-fallback">
        <BotImFileCard path={file.path} name={file.name} />
        <span className="workspace-mention-failure" role="alert">
          {workspaceMentionMediaFailureText(reason)}
        </span>
      </div>
    )
  }
  if (!url) {
    return <span className="workspace-mention-pending">{file.name}</span>
  }
  if (file.kind === 'image') {
    return <img className="host-bot-im-media workspace-mention-image" src={url} alt={file.name} />
  }
  if (file.kind === 'video') {
    return <video className="host-bot-im-media workspace-mention-image" controls src={url} />
  }
  return <audio className="host-bot-im-media" controls src={url} />
}

export function WorkspaceMentionBody({
  sessionId,
  text,
  renderText,
}: {
  sessionId: string
  text: string
  renderText: (chunk: string) => ReactNode
}) {
  const parts = useMemo(() => splitWorkspaceMentions(text), [text])
  if (!parts.some((part) => part.kind === 'file')) return <>{renderText(text)}</>
  const mediaOnly = parts.every((part) => part.kind === 'file' || !part.text.trim())
  return (
    <div className={'workspace-mentions' + (mediaOnly ? ' is-media-only' : '')}>
      {parts.map((part, index) => {
        if (part.kind === 'text') {
          const chunk = part.text.trim()
          if (!chunk) return null
          return <Fragment key={index}>{renderText(chunk)}</Fragment>
        }
        return <MentionMedia key={index} sessionId={sessionId} file={part.file} />
      })}
    </div>
  )
}
