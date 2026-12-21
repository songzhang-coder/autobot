import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ClipboardEvent,
  type DragEvent,
  type KeyboardEvent,
  type RefObject,
} from 'react'
import { postNative } from '../native'
import { composerUploadFailureText } from './composerUploadFailureText'
import { sessionCreateErrorText } from '../sessionCreateErrorText'
import { useHostSlashMenu } from '../useHostSlashMenu'
import { HostSlashMenu } from './HostSlashMenu'
import { ComposerAttachMenu } from '@/features/chat/ComposerAttachMenu'
import {
  composeSendText,
  filesFromDataTransfer,
  isImageMime,
  newAttachmentId,
  composerFileName,
  normalizeComposerFile,
  revokeAttachmentPreview,
  type ComposerAttachment,
} from '@/features/chat/composerAttachments'
import { useChatSession } from '@/features/chat/session/hooks'
import { uploadWorkspaceFiles } from '@/features/chat/uploadWorkspaceFiles'
import { listSlashCommands, type SlashCommandItem } from '@/features/chat/slashCommandList'
import { insertTextareaCommand } from '../hostSlashMenu'
import { chatNotifyFacade as appNotifyController } from '@/features/workbench/facade/ChatNotifyFacade'
import { Codicon, DS_ICON_MD, DS_ICON_SM } from '@/shared/ui'

export type HostChatState = {
  user?: string
  userName?: string
  loggedIn?: boolean
  hasToken?: boolean
  /** Native 正在用本地 token 静默恢复登录 */
  restoring?: boolean
  /** Native 已打开浏览器，正在等授权回跳 */
  browserLogin?: boolean
  /** 登录/连线失败提示（如服务不可达） */
  authMessage?: string
  sessionId?: string
  /** newSession 完成后把 sessionId 绑到该页签 */
  bindTabKey?: string
}
type HostComposerProps = {
  /** 输入框所属会话；空串表示尚未建会话的草稿。 */
  sessionId: string
  draft: string
  onDraftChange: (text: string) => void
  onSend: (text: string) => void
  /** 草稿态发图时先落库建会话，并写好当前 sessionId 供上传 API 使用。 */
  /** 草稿态发附件前建会话；hint 作首条标题兜底（此时附件路径尚未生成）。 */
  onEnsureSession?: (hint?: string) => Promise<string>
  inputRef: RefObject<HTMLTextAreaElement | null>
  placeholder?: string
  /** 非空时锁定输入（如助手迁移工作环境）。 */
  lockedReason?: string
}

/** 胶囊输入框：IME 组字中的 Enter 不发送；粘贴/拖入文件展示缩略图，发送时再上传。 */
export function HostComposer({
  sessionId,
  draft,
  onDraftChange,
  onSend,
  onEnsureSession,
  inputRef,
  placeholder,
  lockedReason,
}: HostComposerProps) {
  const composingRef = useRef(false)
  const composingEndedAt = useRef(0)
  const attachBtnRef = useRef<HTMLButtonElement>(null)
  const uploadInputRef = useRef<HTMLInputElement>(null)
  const attachmentsRef = useRef<ComposerAttachment[]>([])
  const sessionIdRef = useRef(sessionId)
  const prevSessionIdRef = useRef(sessionId)
  const sendingRef = useRef(false)
  const [attachOpen, setAttachOpen] = useState(false)
  const [attachExpanded, setAttachExpanded] = useState(false)
  const [attachCommands, setAttachCommands] = useState<SlashCommandItem[]>([])
  const [attachAnchor, setAttachAnchor] = useState<DOMRect | null>(null)
  const [attachments, setAttachments] = useState<ComposerAttachment[]>([])
  const [dragOver, setDragOver] = useState(false)
  const running = useChatSession(sessionId).turn !== 'idle'
  const uploading = attachments.some((a) => a.status === 'uploading')
  const hasLocalFiles = attachments.some((a) => a.file && a.status !== 'error')
  const hasText = draft.trim().length > 0
  const locked = !!String(lockedReason || '').trim()
  const canSend = (hasText || hasLocalFiles) && !uploading && !sendingRef.current && !locked
  const showSend = !locked && (running || hasText || attachments.length > 0)
  const slash = useHostSlashMenu({ draft, inputRef, onDraftChange })
  const composerPlaceholder = locked
    ? String(lockedReason || '').trim()
    : placeholder || '问点什么…'

  attachmentsRef.current = attachments
  sessionIdRef.current = sessionId

  const closeAttach = useCallback(() => {
    setAttachOpen(false)
    setAttachExpanded(false)
  }, [])

  const clearAttachments = useCallback(() => {
    for (const att of attachmentsRef.current) revokeAttachmentPreview(att)
    attachmentsRef.current = []
    setAttachments([])
  }, [])

  useEffect(() => {
    const prev = prevSessionIdRef.current
    prevSessionIdRef.current = sessionId
    // 草稿 → 正式会话保留粘贴的图；仅在两个真实会话之间切换时清空。
    if (prev && sessionId && prev !== sessionId) clearAttachments()
  }, [sessionId, clearAttachments])

  useEffect(() => {
    return () => {
      for (const att of attachmentsRef.current) revokeAttachmentPreview(att)
    }
  }, [])

  useEffect(() => {
    if (!attachOpen) return
    let cancelled = false
    void listSlashCommands('').then((items) => {
      if (!cancelled) setAttachCommands(items)
    })
    return () => {
      cancelled = true
    }
  }, [attachOpen])

  const patchAttachment = useCallback((id: string, patch: Partial<ComposerAttachment>) => {
    setAttachments((prev) => {
      const next = prev.map((a) => (a.id === id ? { ...a, ...patch } : a))
      attachmentsRef.current = next
      return next
    })
  }, [])

  const removeAttachment = useCallback((id: string) => {
    setAttachments((prev) => {
      const target = prev.find((a) => a.id === id)
      if (target) revokeAttachmentPreview(target)
      const next = prev.filter((a) => a.id !== id)
      attachmentsRef.current = next
      return next
    })
  }, [])

  /** 粘贴/拖入只落本地缩略图，等发送时再上传（避免无会话时上传失败丢图）。 */
  const enqueueComposerFiles = useCallback((fileList: ArrayLike<File>, source: 'paste' | 'drop' | 'pick') => {
    const raw = Array.from(fileList || [])
    if (!raw.length) return
    const pending: ComposerAttachment[] = raw.map((rawFile) => {
      const fileName = composerFileName(rawFile, source)
      const file = normalizeComposerFile(rawFile, source)
      return {
        id: newAttachmentId(),
        fileName,
        mimeType: file.type || 'application/octet-stream',
        previewUrl: isImageMime(file.type) ? URL.createObjectURL(file) : null,
        file,
        path: null,
        status: 'pending' as const,
      }
    })
    setAttachments((prev) => {
      const next = [...prev, ...pending]
      attachmentsRef.current = next
      return next
    })
  }, [])

  const uploadPendingAttachments = useCallback(async (): Promise<ComposerAttachment[]> => {
    const current = attachmentsRef.current
    const need = current.filter((a) => a.file && (a.status === 'pending' || a.status === 'error' || (a.status === 'ready' && !a.path)))
    if (!need.length) return current.filter((a) => a.status === 'ready' && a.path)
    // await 之后 React setState 可能尚未刷 ref；本地同步改 attachmentsRef，再交给 patch 重绘。
    const syncPatch = (id: string, patch: Partial<ComposerAttachment>) => {
      attachmentsRef.current = attachmentsRef.current.map((a) => (a.id === id ? { ...a, ...patch } : a))
      patchAttachment(id, patch)
    }
    for (const att of need) {
      syncPatch(att.id, { status: 'uploading', error: undefined })
      try {
        const uploaded = await uploadWorkspaceFiles([att.file!], '', [att.fileName])
        const path = uploaded[0]
        if (!path) throw new Error('upload returned empty path')
        syncPatch(att.id, { path, status: 'ready' })
      } catch (error) {
        const message = composerUploadFailureText(error)
        syncPatch(att.id, { status: 'error', error: message })
        throw error
      }
    }
    return attachmentsRef.current.filter((a) => a.status === 'ready' && a.path)
  }, [patchAttachment])

  const send = useCallback(() => {
    if (locked || sendingRef.current) return
    const current = attachmentsRef.current
    if (current.some((a) => a.status === 'uploading')) return
    const needsUpload = current.some((a) => a.file && a.status !== 'ready')
    if (!draft.trim() && !current.some((a) => a.file)) return

    void (async () => {
      sendingRef.current = true
      try {
        if (needsUpload) {
          let sid = String(sessionIdRef.current || '').trim()
          if (!sid) {
            if (!onEnsureSession) {
              appNotifyController.error('请先选择工作环境并创建会话')
              return
            }
                        try {
              sid = String((await onEnsureSession(draft.trim() || undefined)) || '').trim()
            } catch (error) {
              appNotifyController.error(sessionCreateErrorText(error))
              return
            }
            if (!sid) {
              appNotifyController.error(sessionCreateErrorText())
              return
            }
            sessionIdRef.current = sid
          }
          appNotifyController.info('正在上传…')
          await uploadPendingAttachments()
        }
        const text = composeSendText(draft, attachmentsRef.current)
        if (!text.trim()) return
        onSend(text)
        onDraftChange('')
        clearAttachments()
        if (inputRef.current) inputRef.current.style.height = '22px'
      } catch (error) {
        appNotifyController.error(composerUploadFailureText(error))
      } finally {
        sendingRef.current = false
      }
    })()
  }, [
    clearAttachments,
    draft,
    inputRef,
    locked,
    onDraftChange,
    onEnsureSession,
    onSend,
    uploadPendingAttachments,
  ])

  const applyCommand = useCallback(
    (item: SlashCommandItem) => {
      const el = inputRef.current
      const cursor = el?.selectionStart ?? draft.length
      const next = insertTextareaCommand(draft, cursor, item.insertText)
      onDraftChange(next.text)
      closeAttach()
      requestAnimationFrame(() => {
        if (!el) return
        el.focus()
        el.setSelectionRange(next.cursor, next.cursor)
        el.style.height = '22px'
        el.style.height = Math.min(88, el.scrollHeight) + 'px'
      })
    },
    [closeAttach, draft, inputRef, onDraftChange],
  )

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (slash.onKeyDown(e)) return
    if (e.key !== 'Enter') return
    if (e.shiftKey) return
    if (e.nativeEvent.isComposing || composingRef.current) {
      e.preventDefault()
      return
    }
    if (Date.now() - composingEndedAt.current < 80) {
      e.preventDefault()
      return
    }
    e.preventDefault()
    send()
  }

  const onPaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    const files = filesFromDataTransfer(e.clipboardData)
    if (!files.length) return
    e.preventDefault()
    const text = e.clipboardData.getData('text/plain')
    if (text) {
      const el = inputRef.current
      const start = el?.selectionStart ?? draft.length
      const end = el?.selectionEnd ?? start
      const next = draft.slice(0, start) + text + draft.slice(end)
      onDraftChange(next)
      requestAnimationFrame(() => {
        if (!el) return
        const cursor = start + text.length
        el.setSelectionRange(cursor, cursor)
        el.style.height = '22px'
        el.style.height = Math.min(88, el.scrollHeight) + 'px'
      })
    }
    void enqueueComposerFiles(files, 'paste')
  }

  const onDragEnter = (e: DragEvent<HTMLDivElement>) => {
    if (![...e.dataTransfer.types].includes('Files')) return
    e.preventDefault()
    setDragOver(true)
  }

  const onDragOver = (e: DragEvent<HTMLDivElement>) => {
    if (![...e.dataTransfer.types].includes('Files')) return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'copy'
    setDragOver(true)
  }

  const onDragLeave = (e: DragEvent<HTMLDivElement>) => {
    if (e.currentTarget.contains(e.relatedTarget as Node)) return
    setDragOver(false)
  }

  const onDrop = (e: DragEvent<HTMLDivElement>) => {
    setDragOver(false)
    const files = filesFromDataTransfer(e.dataTransfer)
    if (!files.length) return
    e.preventDefault()
    void enqueueComposerFiles(files, 'drop')
  }

  return (
    <div
      className={'host-composer-shell' + (dragOver ? ' is-dragover' : '')}
      onDragEnter={onDragEnter}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
    >
      <HostSlashMenu
        open={slash.open}
        items={slash.items}
        highlight={slash.highlight}
        onSelect={slash.selectItem}
      />
      <div className="host-composer">
        <input
          ref={uploadInputRef}
          type="file"
          className="workspace-upload-input"
          multiple
          accept="*/*"
          hidden
          onChange={(event) => {
            const files = event.currentTarget.files
            if (files?.length) void enqueueComposerFiles(files, 'pick')
            event.currentTarget.value = ''
          }}
        />
        {attachments.length > 0 ? (
          <ul className="host-composer-attachments" aria-label="待发送附件">
            {attachments.map((att) => (
              <li
                key={att.id}
                className={
                  'host-composer-thumb' +
                  (att.previewUrl ? ' is-image' : ' is-file') +
                  (att.status === 'uploading' ? ' is-uploading' : '') +
                  (att.status === 'error' ? ' is-error' : '')
                }
                title={att.error || att.fileName}
              >
                {att.previewUrl ? (
                  <img src={att.previewUrl} alt={att.fileName} />
                ) : (
                  <span className="host-composer-thumb-file">
                    <Codicon name="file" size={DS_ICON_MD} />
                    <span className="host-composer-thumb-name">{att.fileName}</span>
                  </span>
                )}
                {att.status === 'uploading' ? (
                  <span className="host-composer-thumb-busy" aria-hidden />
                ) : null}
                <button
                  type="button"
                  className="host-composer-thumb-remove"
                  aria-label={'移除 ' + att.fileName}
                  onClick={() => removeAttachment(att.id)}
                >
                  <Codicon name="close" size={DS_ICON_SM} />
                </button>
              </li>
            ))}
          </ul>
        ) : null}
        <div className="host-composer-row">
          <button
            ref={attachBtnRef}
            type="button"
            className={
              'ds-btn ds-btn-ghost ds-btn-icon host-add-btn' + (attachOpen ? ' is-open' : '')
            }
            title="添加命令或上传文件"
            aria-label="添加"
            aria-haspopup="menu"
            aria-expanded={attachOpen}
            aria-controls="composerAttachMenu"
            disabled={uploading || locked}
            onClick={() => {
              if (locked || attachOpen) {
                if (attachOpen) closeAttach()
                return
              }
              setAttachAnchor(attachBtnRef.current?.getBoundingClientRect() ?? null)
              setAttachExpanded(false)
              setAttachOpen(true)
            }}
          >
            <Codicon name="add" size={DS_ICON_MD} />
          </button>
          <ComposerAttachMenu
            open={attachOpen}
            anchorRect={attachAnchor}
            commands={attachCommands}
            expanded={attachExpanded}
            uploadBusy={uploading}
            onSelectCommand={applyCommand}
            onExpand={() => setAttachExpanded(true)}
            onUpload={() => {
              closeAttach()
              const input = uploadInputRef.current
              if (!input) return
              input.value = ''
              input.click()
            }}
            onClose={closeAttach}
          />
          <textarea
            ref={inputRef}
            rows={1}
            value={draft}
            placeholder={composerPlaceholder}
            disabled={locked}
            readOnly={locked}
            onChange={(e) => {
              if (locked) return
              onDraftChange(e.target.value)
              const el = e.target
              el.style.height = '22px'
              el.style.height = Math.min(88, el.scrollHeight) + 'px'
            }}
            onKeyDown={onKeyDown}
            onPaste={onPaste}
            onBlur={slash.onBlur}
            onCompositionStart={() => {
              composingRef.current = true
            }}
            onCompositionEnd={() => {
              composingRef.current = false
              composingEndedAt.current = Date.now()
            }}
          />
          {showSend ? (
            <button
              type="button"
              className={
                'ds-btn ds-btn-icon host-send' +
                (running && !canSend ? ' is-running' : '')
              }
              aria-label={running && !canSend ? '停止' : '发送'}
              title={running && canSend ? '纠正当前回合' : undefined}
              disabled={locked || (uploading && !(running && !canSend))}
              onClick={() => {
                if (canSend) {
                  send()
                  return
                }
                if (running && sessionId) postNative({ type: 'abort', sessionId })
              }}
            >
              {running && !canSend ? (
                <Codicon name="debug-stop" size={DS_ICON_MD} />
              ) : (
                <Codicon name="send" size={DS_ICON_MD} />
              )}
            </button>
          ) : null}
        </div>
      </div>
    </div>
  )
}
