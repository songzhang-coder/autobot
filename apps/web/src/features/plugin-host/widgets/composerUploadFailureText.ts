/**
 * 聊天输入框附件上传失败的中文指引：上传接口成功但没有返回工作区路径时，
 * 过去把英文 `upload returned empty path` 直接弹给用户；断网/配额等异常也缺少
 * 可执行下一步。这里按错误特征统一给出中文原因与下一步，未知错误保留原文兜底。
 */
function rawText(error: unknown): string {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  return String(error ?? '').trim()
}

export function composerUploadFailureText(error: unknown): string {
  const raw = rawText(error)
  if (!raw) return '附件上传失败；请重新选择文件发送，若持续失败请刷新页面后重试。'
  if (/upload returned empty path|empty path|missing path|path.*(?:为空|缺失)/i.test(raw)) {
    return '文件已上传，但服务端没有返回工作区路径；请重新发送一次，若仍失败请刷新页面并查看网关日志。'
  }
  if (/unauthorized|401|登录.*(?:失效|过期)/i.test(raw)) {
    return '登录状态已失效；请刷新页面重新登录后再上传。'
  }
  if (/forbidden|403|没有权限|权限不足/i.test(raw)) {
    return '当前账号没有该工作区的上传权限；请联系工作区管理员或换一个工作区。'
  }
  if (/too large|413|payload.*large|超过.*(?:大小|限制)/i.test(raw)) {
    return '文件超过上传大小限制；请压缩或拆分后重试。'
  }
  if (/quota|storage|空间不足|磁盘/i.test(raw)) {
    return '工作区存储空间不足；请清理文件或换一个工作区后重试。'
  }
  if (/failed to fetch|load failed|networkerror|fetch failed|网络/i.test(raw)) {
    return '无法连接网关：请确认网关进程在运行、网络可达，然后重试。'
  }
  return `附件上传失败：${raw}；请重新发送，若持续失败请刷新页面或查看网关日志。`
}
