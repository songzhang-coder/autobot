import { chatRepoFacade } from '@/features/workbench/ChatRepoFacade'
import { uploadErrorText } from './uploadErrorText'

const MAX_UPLOAD_FILES_PER_BATCH = 500

/** 逐个 POST 上传到当前会话工作区 targetDir，返回工作区根相对路径（供 @workspace/…）。 */
export async function uploadWorkspaceFiles(
  fileList: ArrayLike<File>,
  targetDir = '',
  fileNames?: ArrayLike<string>,
): Promise<string[]> {
  const files = Array.from(fileList || [])
  if (!files.length) return []
  if (files.length > MAX_UPLOAD_FILES_PER_BATCH) {
    throw new Error('单次最多上传 ' + MAX_UPLOAD_FILES_PER_BATCH + ' 个文件')
  }
  const uploadUrl = chatRepoFacade.buildUrl('upload')
  if (!uploadUrl) {
    throw new Error('当前会话目录由 Agent 在 CWD 管理文件')
  }
  const names = fileNames ? Array.from(fileNames) : []
  const uploaded: string[] = []
  for (let i = 0; i < files.length; i++) {
    const file = files[i]
    const overrideName = String(names[i] || '').trim()
    const rel =
      (file as File & { webkitRelativePath?: string }).webkitRelativePath ||
      overrideName ||
      file.name
    const form = new FormData()
    // 第三参强制服务端收到的文件名（粘贴图在部分运行时 File.name 改不掉）。
    if (overrideName) form.append('file', file, overrideName)
    else form.append('file', file)
    form.append('path', targetDir)
    if (rel) form.append('relativePath', rel)
    const res = await fetch(uploadUrl, { method: 'POST', body: form })
    // 直接读原始信封：失败时交给 uploadErrorText 统一翻译，别把英文 message 或状态码丢给用户。
    const payload = (await res.json().catch(() => null)) as
      | { data?: { path?: string; message?: string }; message?: string; path?: string }
      | null
    if (!res.ok) {
      throw new Error(uploadErrorText(res, payload, uploaded.length))
    }
    const data = (payload?.data ?? payload ?? {}) as { path?: string; message?: string }
    if (data.path) uploaded.push(data.path)
  }
  return uploaded
}
