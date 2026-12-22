/**
 * 记忆页的纯模型函数（无 React / 无网络）：层与来源文案、时间格式、查询串、表单校验、空态提示。
 * 口径：所有给用户看的文案都是中文，并尽量带上「下一步怎么办」。
 */

export type MemoryLayerValue = 'profile' | 'projects' | 'episodic'

export const MEMORY_LAYERS: ReadonlyArray<{
  value: MemoryLayerValue
  label: string
  hint: string
}> = [
  { value: 'profile', label: '常驻（profile）', hint: '始终注入每轮对话，适合长期偏好与身份信息' },
  { value: 'projects', label: '项目（projects）', hint: '命中关键词时注入，适合项目约定与背景' },
  { value: 'episodic', label: '情景（episodic）', hint: '按检索命中，适合零散经历与结论' },
]

export const MEMORY_LAYER_VALUES: readonly string[] = MEMORY_LAYERS.map((row) => row.value)

export function memoryLayerLabel(layer: string): string {
  const row = MEMORY_LAYERS.find((item) => item.value === layer)
  return row ? row.label : String(layer ?? '')
}

export function memoryLayerHint(layer: string): string {
  const row = MEMORY_LAYERS.find((item) => item.value === layer)
  return row ? row.hint : ''
}

export function normalizeMemoryLayer(raw: string): MemoryLayerValue | '' {
  const value = String(raw ?? '').trim().toLowerCase()
  return MEMORY_LAYER_VALUES.includes(value) ? (value as MemoryLayerValue) : ''
}

export function memorySourceLabel(source: string): string {
  const raw = String(source ?? '').trim()
  if (!raw) return '未知来源'
  switch (raw) {
    case 'web':
      return '网页（web）'
    case 'agent':
      return '智能体（agent）'
    case 'cli':
      return '命令行（cli）'
    case 'api':
      return '接口（api）'
    default:
      return raw
  }
}

/** 相对时间：按调用方传入的 now（秒）计算，避免测试依赖真实时钟；未来时间按「刚刚」。 */
export function formatMemoryRelativeTime(ts: number, now: number): string {
  if (!Number.isFinite(ts) || !Number.isFinite(now) || ts <= 0) return '时间未知'
  const diff = Math.max(0, Math.floor(now - ts))
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  return `${Math.floor(diff / 86400)} 天前`
}

/** 绝对 UTC 时间（秒），用于 tooltip / 精确核对。 */
export function formatMemoryAbsoluteTime(ts: number): string {
  if (!Number.isFinite(ts) || ts <= 0) return '时间未知'
  const iso = new Date(ts * 1000).toISOString()
  return `${iso.slice(0, 10)} ${iso.slice(11, 16)} UTC`
}

export type MemoryQueryInput = {
  botId: string
  layer?: string
  q?: string
  limit?: number
}

export function memoryQueryString(input: MemoryQueryInput): string {
  const params = new URLSearchParams()
  params.set('botId', String(input.botId ?? '').trim())
  const layer = normalizeMemoryLayer(String(input.layer ?? ''))
  if (input.layer && input.layer !== 'all' && layer) params.set('layer', layer)
  const q = String(input.q ?? '').trim()
  if (q) params.set('q', q)
  if (typeof input.limit === 'number' && Number.isFinite(input.limit) && input.limit > 0) {
    params.set('limit', String(Math.floor(input.limit)))
  }
  return params.toString()
}

export type MemoryValidationInput = {
  layer: string
  key: string
  content: string
  query?: string
}

export const MEMORY_CONTENT_MAX = 64 * 1024
export const MEMORY_KEY_MAX = 200
export const MEMORY_QUERY_MAX = 200

export function memoryValidationError(input: MemoryValidationInput): string {
  const layer = normalizeMemoryLayer(input.layer)
  if (!layer) {
    return '记忆层非法：请选择 常驻（profile）、项目（projects）或 情景（episodic） 之一后重试。'
  }
  const key = String(input.key ?? '').trim()
  if ([...key].length > MEMORY_KEY_MAX) {
    return `记忆 key 过长（上限 ${MEMORY_KEY_MAX} 个字符），请缩短 key 后重试。`
  }
  const content = String(input.content ?? '')
  if (content.trim() === '') return '记忆内容不能为空，请填写要记住的内容后重试。'
  if ([...content].length > MEMORY_CONTENT_MAX) {
    return `记忆内容过长（上限 ${MEMORY_CONTENT_MAX} 个字符），请拆分或精简后重试。`
  }
  const query = String(input.query ?? '').trim()
  if ([...query].length > MEMORY_QUERY_MAX) {
    return `搜索词过长（上限 ${MEMORY_QUERY_MAX} 个字符），请缩短搜索词后重试。`
  }
  return ''
}

export function memoryEmptyHint(input: { filtered: boolean; query: string }): string {
  const query = String(input.query ?? '').trim()
  if (query) return '没有找到匹配该搜索词的记忆，请换个搜索词或清空搜索框后重试。'
  if (input.filtered) return '当前筛选条件下还没有记忆，请切换记忆层或清除筛选后查看全部。'
  return '这个助手还没有任何记忆：可以在右侧新建一条，或在对话里让它自然记住偏好。'
}

/** 深链 /settings/memory：直接打开记忆弹层。 */
export function isMemorySettingsPath(pathname: string): boolean {
  const normalized = String(pathname ?? '').replace(/\/+$/, '')
  return normalized === '/settings/memory'
}
