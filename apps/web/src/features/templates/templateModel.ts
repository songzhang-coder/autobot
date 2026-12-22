/** 模板展示与预填纯函数：分类标签、周期说明、工具状态、岗位职责文案与失败指引。 */
import { userFacingError } from '@/shared/api'
import type { BotTemplate, BotTemplateTool, BotTemplateWakeCron } from './botTemplatesApi'

const CATEGORY_LABELS: Record<string, string> = {
  daily: '日程',
  monitor: '监测',
  dev: '研发',
}

export function templateCategoryLabel(category: string): string {
  return CATEGORY_LABELS[String(category || '').trim()] || '其他'
}

export function wakeCronSummary(entries: readonly BotTemplateWakeCron[]): string[] {
  return entries
    .filter((entry) => String(entry.expr || '').trim())
    .map((entry) => {
      const expr = String(entry.expr || '').trim()
      const tz = String(entry.tz || '').trim() || 'Asia/Shanghai'
      const text = String(entry.text || '').trim()
      return `cron ${expr} · ${tz}${text ? ` · ${text}` : ''}`
    })
}

export function toolRequirementText(tool: BotTemplateTool): string {
  const demand = tool.required ? '需要开启' : '可选'
  const state = tool.defaultEnabled ? '默认已开启' : '默认关闭'
  return `${tool.name}：${demand}（${state}）`
}

/** 预填「岗位职责」：模板说明 + 岗位要求 + 能力边界（只写入现有表单支持的字段）。 */
export function templateDutyText(tpl: BotTemplate): string {
  const lines: string[] = [`你是「${tpl.name}」助手：${tpl.desc}`]
  if (tpl.promptSkills.length) {
    lines.push('', '岗位要求：')
    for (const skill of tpl.promptSkills) lines.push(`- ${skill}`)
  }
  if (tpl.boundaries.length) {
    lines.push('', '能力边界（必须遵守，不要承诺未实现的能力）：')
    for (const boundary of tpl.boundaries) lines.push(`- ${boundary}`)
  }
  return lines.join('\n').trim()
}

/** 需要贴到 runtime 配置里的工具片段（仅非空 configHint）。 */
export function templateExecConfigHints(tpl: BotTemplate): string[] {
  return tpl.tools
    .filter((tool) => String(tool.configHint || '').trim())
    .map((tool) => `${tool.name}： ${tool.configHint.trim()}`)
}

/** 模板试运行预览失败的中文指引：区分登录失效 / 无权限 / 模板不存在 / 网络不可达。 */
export function templatePreviewFailureText(error: unknown): string {
  const raw =
    error instanceof Error && error.message.trim()
      ? error.message.trim()
      : String(error ?? '').trim()
  if (/unauthenticated|未登录|登录已过期|登录状态已失效/i.test(raw)) {
    return '加载试运行预览失败：登录状态已失效，请重新登录后重试。'
  }
  if (/403|forbidden|无权限|permission denied/i.test(raw)) {
    return '加载试运行预览失败：当前账号没有权限查看预览，请确认登录账号。'
  }
  if (/404|not found|未找到模板|接口或资源不存在/i.test(raw)) {
    return '加载试运行预览失败：模板不存在或网关版本过旧，请刷新模板列表后重试。'
  }
  return `加载试运行预览失败：${userFacingError(error)}`
}

/** 模板加载失败的中文指引：区分登录失效 / 无权限 / 网关过旧 / 网络不可达。 */
export function templateLoadFailureText(error: unknown): string {
  const raw =
    error instanceof Error && error.message.trim()
      ? error.message.trim()
      : String(error ?? '').trim()
  if (/unauthenticated|未登录|登录已过期|登录状态已失效/i.test(raw)) {
    return '加载模板失败：登录状态已失效，请重新登录后重试。'
  }
  if (/403|forbidden|无权限|permission denied/i.test(raw)) {
    return '加载模板失败：当前账号没有权限读取模板，请确认登录账号。'
  }
  if (/404|not found|接口或资源不存在/i.test(raw)) {
    return '加载模板失败：网关没有模板接口，可能版本过旧；请升级网关或刷新页面后重试。'
  }
  return `加载模板失败：${userFacingError(error)}`
}
