/**
 * 宿主界面事件失败（P56-A）：插件事件发不出去、或订阅者在后台处理失败时，
 * 原来直接把英文原文（`Failed to fetch` / `no plugin ...`）弹给用户。
 * 这里按已知原因给出中文原因与下一步，未知原因保留原文并补排查建议。
 */

/** 常见原因的判定与文案；顺序即优先级（先具体、后兜底）。 */
const HINTS: Array<{ test: (s: string) => boolean; text: (event: string) => string }> = [
  {
    test: (s) => s.includes('当前没有会话'),
    text: () => '还没有会话：先在工作环境里创建会话，再点击插件按钮或菜单',
  },
  {
    test: (s) => s.includes('没有可以处理它的插件') || s.includes('no plugin') || s.includes('noSubscriber'),
    text: (e) => `没有插件处理「${e}」：到「插件中心」安装或启用对应插件后再试`,
  },
  {
    test: (s) => s.includes('unauthorized') || s.includes('unauthenticated') || s.includes('invalid token') || s.includes('401'),
    text: (e) => `「${e}」没有通过鉴权：登录可能已过期，重新登录后再试`,
  },
  {
    test: (s) => s.includes('forbidden') || s.includes('permission') || s.includes('403'),
    text: (e) => `「${e}」被拒绝：当前账号可能没有该权限，确认插件与设备归属后再试`,
  },
  {
    test: (s) => s.includes('conflict') || s.includes('already exists') || s.includes('409'),
    text: (e) => `「${e}」与正在进行的同名操作冲突：稍等片刻再试`,
  },
  {
    test: (s) => s.includes('timeout') || s.includes('deadline') || s.includes('超时'),
    text: (e) => `「${e}」等待网关响应超时：确认网关进程与网络正常后重试`,
  },
  {
    test: (s) => s.includes('failed to fetch') || s.includes('load failed') || s.includes('network') || s.includes('ECONN'),
    text: (e) => `无法连接网关，没能把「${e}」发出去：确认网关在运行、网络正常后重试`,
  },
  {
    test: (s) => s.includes('not found') || s.includes('404'),
    text: (e) => `「${e}」找不到目标：对应插件可能已卸载或被更新，到「插件中心」确认后再试`,
  },
]

/** 中文兜底：有汉字就不再翻译，只补一句排查建议。 */
function looksChinese(s: string): boolean {
  return /[\u4e00-\u9fa5]/.test(s)
}

/**
 * 插件事件失败文案：`event` 是事件名，`reason` 是原始错误或字符串。
 * 已带中文的原文保留（例如宿主自己抛的「参数无效」），其余按已知原因翻译。
 */
export function pluginEventErrorText(event: string, reason?: unknown): string {
  const eventName = String(event || '').trim() || '该操作'
  const raw = (reason instanceof Error ? reason.message : String(reason == null ? '' : reason)).trim()
  const lower = raw.toLowerCase()
  for (const hint of HINTS) {
    if (hint.test(lower) || hint.test(raw)) return hint.text(eventName)
  }
  if (raw && looksChinese(raw)) return raw
  if (!raw) return `「${eventName}」失败：可稍后重试；反复失败请到网关日志查看原因`
  return `「${eventName}」失败（${raw}）：可稍后重试；反复失败请到网关日志查看原因`
}
