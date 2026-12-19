/**
 * 助手设置弹窗搜索键盘模型（P50-B 从 HostBotSettingsModal 抽出）：
 * 弹窗内直接打字即写入搜索框，Backspace 删除，Escape 清空。
 */
export function nextBotSettingsSearchQuery(query: string, key: string): string | null {
  if (key === 'Escape') return query ? '' : null
  if (key === 'Backspace') return query ? query.slice(0, -1) : null
  if (key.length !== 1) return null
  return query + key
}

export type BotSettingsEditableTargetLike = {
  tagName?: string
  isContentEditable?: boolean
}

/** 焦点在其它表单控件或可编辑区域内时，不拦截按键作为搜索输入。 */
export function isBotSettingsEditableTarget(
  target: BotSettingsEditableTargetLike | null | undefined,
): boolean {
  if (!target) return false
  if (target.isContentEditable) return true
  const tag = String(target.tagName || '').toUpperCase()
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
}
