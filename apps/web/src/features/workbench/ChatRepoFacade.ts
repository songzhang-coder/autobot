import { httpOriginForApi } from '@/shared/api'
import { openFileInThisWindow, revealFolderInThisWindow } from '@/features/plugin-host/filesNavigateUi'
import { getCurrentSessionId, getCurrentWorkspaceUserId } from './WorkbenchRuntime'
import { appNotifyController } from './AppNotifyController'
import { workbenchFileOpenFailureText } from './workbenchFileOpenFailureText'


type ChatRepoFacade = {
  buildUrl: (kind: string, params?: Record<string, unknown>) => string
  openFileAt: (path: string, line?: number) => Promise<void>
  openFolderAt: (dir: string) => Promise<void>
  openFileDiffAt: (
    path: string,
    originalContent: string,
    modifiedContent: string,
  ) => Promise<void>
}

function cwdApiUrl(kind: string, params?: Record<string, unknown>): string {
  const sessionId = getCurrentSessionId()
  if (!sessionId) return ''
  let userId = ''
  try {
    userId = getCurrentWorkspaceUserId()
  } catch {
    return ''
  }
  if (!userId) return ''
  const u = new URL('/api/workspace/cwd/' + kind, httpOriginForApi() + '/')
  u.searchParams.set('userId', userId)
  u.searchParams.set('sessionId', sessionId)
  const p = params || {}
  if (p.path != null && String(p.path) !== '') u.searchParams.set('path', String(p.path))
  if (p.q != null && String(p.q) !== '') u.searchParams.set('q', String(p.q))
  if (p.limit != null) u.searchParams.set('limit', String(p.limit))
  return u.toString()
}

async function openFileAt(path: string, line?: number): Promise<void> {
  try {
    await openFileInThisWindow(path, line)
    } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    const text = workbenchFileOpenFailureText('open', err)
    if (msg.includes('文件不存在')) appNotifyController.warn(text)
    else appNotifyController.error(text)
  }
}

async function openFolderAt(dir: string): Promise<void> {
  try {
    await revealFolderInThisWindow(dir)
  } catch (err) {
    appNotifyController.error(workbenchFileOpenFailureText('reveal', err))
  }
}

async function openFileDiffAt(path: string): Promise<void> {
  const raw = String(path || '').trim()
  if (raw) appNotifyController.info('文件路径：' + raw)
}

/** Chat 打开文件：本窗页签 + HTTP 校验 + 本窗投递；@ 搜索/上传走会话 CWD API。 */
export const chatRepoFacade: ChatRepoFacade = {
  buildUrl: cwdApiUrl,
  openFileAt,
  openFolderAt,
  openFileDiffAt,
}
