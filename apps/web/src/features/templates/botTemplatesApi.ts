/**
 * 内置场景模板只读接口：GET /api/bot-templates。
 * 返回模板列表（{ok,data,total} 信封），前端只负责展示与预填；模板数据源在服务端
 * apps/server/internal/bots/templates.go，能力边界以服务端文案为准。
 */
import { httpOriginForApi, parseApiList } from '@/shared/api'

export type BotTemplateTool = {
  name: string
  required: boolean
  defaultEnabled: boolean
  note: string
  configHint: string
}

export type BotTemplateWakeCron = {
  id: string
  expr: string
  tz: string
  text: string
}

export type BotTemplate = {
  id: string
  name: string
  desc: string
  category: string
  promptSkills: string[]
  wakeCron: BotTemplateWakeCron[]
  tools: BotTemplateTool[]
  memoryHints: string[]
  previewSample: string
  boundaries: string[]
  createHints: string[]
}

function apiUrl(path: string): string {
  return new URL(path, httpOriginForApi() + '/').toString()
}

function textOf(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

function stringList(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  const out: string[] = []
  for (const row of value) {
    const text = textOf(row)
    if (text) out.push(text)
  }
  return out
}

function normalizeTools(value: unknown): BotTemplateTool[] {
  if (!Array.isArray(value)) return []
  const out: BotTemplateTool[] = []
  for (const row of value) {
    if (!row || typeof row !== 'object') continue
    const item = row as Record<string, unknown>
    const name = textOf(item.name)
    if (!name) continue
    out.push({
      name,
      required: item.required === true,
      defaultEnabled: item.defaultEnabled === true,
      note: textOf(item.note),
      configHint: textOf(item.configHint),
    })
  }
  return out
}

function normalizeWakeCron(value: unknown): BotTemplateWakeCron[] {
  if (!Array.isArray(value)) return []
  const out: BotTemplateWakeCron[] = []
  for (const row of value) {
    if (!row || typeof row !== 'object') continue
    const item = row as Record<string, unknown>
    const expr = textOf(item.expr)
    if (!expr) continue
    out.push({
      id: textOf(item.id),
      expr,
      tz: textOf(item.tz),
      text: textOf(item.text),
    })
  }
  return out
}

/** 规范化单条模板；缺少 id/name 的坏数据直接丢弃，避免列表整体渲染失败。 */
export function normalizeBotTemplate(raw: unknown): BotTemplate | null {
  if (!raw || typeof raw !== 'object') return null
  const item = raw as Record<string, unknown>
  const id = textOf(item.id)
  const name = textOf(item.name)
  if (!id || !name) return null
  return {
    id,
    name,
    desc: textOf(item.desc),
    category: textOf(item.category),
    promptSkills: stringList(item.promptSkills),
    wakeCron: normalizeWakeCron(item.wakeCron),
    tools: normalizeTools(item.tools),
    memoryHints: stringList(item.memoryHints),
    previewSample: typeof item.previewSample === 'string' ? item.previewSample : '',
    boundaries: stringList(item.boundaries),
    createHints: stringList(item.createHints),
  }
}

/** 拉取内置模板列表（只读）。失败时抛出带中文指引的 Error。 */
export async function fetchBotTemplates(): Promise<BotTemplate[]> {
  const res = await fetch(apiUrl('/api/bot-templates'), { credentials: 'include' })
  const { items } = await parseApiList<unknown>(res)
  return items
    .map(normalizeBotTemplate)
    .filter((row): row is BotTemplate => row !== null)
}
