import {
  contributionsTerminal,
  fetchPluginContributions,
  getPluginContributionsSnapshot,
  refreshPluginContributions,
  type PluginContributionsSnapshot,
} from '@/features/plugins/contributionHost'
import {
  botChannelSlotsOf,
  botIdOf,
  botListTitle,
  botLlmSlotOf,
  botWakeSlotsOf,
  botWorkspaceDeviceOf,
  type BotListItem,
} from '../botListApi'
import { runPluginAction } from '../pluginFetch'
import type {
  HostBotChannelSlotOption,
  HostBotModelOption,
} from './HostBotSettingsModal'

export function parsePluginProviderRows(row: unknown): HostBotModelOption[] {
  const obj = row && typeof row === 'object' ? (row as Record<string, unknown>) : null
  const error = String(obj?.error || '').trim()
  if (error) throw new Error(error)
  const providers = Array.isArray(obj?.providers) ? obj.providers : []
  const out: HostBotModelOption[] = []
  for (const item of providers) {
    if (!item || typeof item !== 'object') continue
    const provider = item as Record<string, unknown>
    const value = String(provider.id || '').trim()
    if (!value) continue
    const label = String(provider.label || '').trim() || value
    out.push({ value, label })
  }
  return out
}

export function parsePluginSlots(
  data: unknown,
  plugin: string,
  occupied: Map<string, string>,
  seen: Set<string>,
): HostBotChannelSlotOption[] {
  const obj = data && typeof data === 'object' ? (data as Record<string, unknown>) : null
  const error = String(obj?.error || '').trim()
  if (error) throw new Error(error)
  const slots = Array.isArray(obj?.slots) ? obj.slots : []
  const out: HostBotChannelSlotOption[] = []
  for (const item of slots) {
    if (!item || typeof item !== 'object') continue
    const slot = item as Record<string, unknown>
    const slotId = String(slot.id || '').trim()
    if (!slotId) continue
    const value = `${plugin}/${slotId}`
    if (seen.has(value)) continue
    seen.add(value)
    const title = String(slot.title || '').trim() || slotId
    out.push({
      value,
      label: title,
      occupiedBy: occupied.get(value) || '',
    })
  }
  return out
}

export async function loadProviderOptions(
  plugin: string,
  sessionId?: string,
): Promise<HostBotModelOption[]> {
  const body = await runPluginAction({
    sessionId: String(sessionId || '').trim() || undefined,
    plugin,
    action: 'listProviders',
  })
  return parsePluginProviderRows(body)
}

export async function loadModelProviderOptions(sessionId?: string): Promise<HostBotModelOption[]> {
  const out: HostBotModelOption[] = []
  const seen = new Set<string>()
  const pluginRows = await loadProviderOptions('llm', sessionId)
  for (const row of pluginRows) {
    if (!row.value || seen.has(row.value)) continue
    seen.add(row.value)
    out.push(row)
  }
  return out
}

export async function loadSlotOptions(
  contrib: { plugin?: string; action?: string }[],
  occupied: Map<string, string>,
  sessionId?: string,
): Promise<HostBotChannelSlotOption[]> {
  const out: HostBotChannelSlotOption[] = []
  const seen = new Set<string>()
  for (const row of contrib) {
    const plugin = String(row.plugin || '').trim()
    const action = String(row.action || '').trim()
    if (!plugin || !action) continue
    const body = await runPluginAction({
      sessionId: String(sessionId || '').trim() || undefined,
      plugin,
      action,
    })
    out.push(...parsePluginSlots(body, plugin, occupied, seen))
  }
  return out
}

export function slotAlsoBoundMap(
  bots: BotListItem[],
  currentBotId: string,
  refsOf: (bot: BotListItem) => string[],
): Map<string, string> {
  const titles = new Map<string, string[]>()
  for (const bot of bots) {
    const id = botIdOf(bot)
    if (!id || id === currentBotId) continue
    const title = botListTitle(bot)
    for (const ref of refsOf(bot)) {
      const rows = titles.get(ref) || []
      if (!rows.includes(title)) rows.push(title)
      titles.set(ref, rows)
    }
  }
  const occupied = new Map<string, string>()
  for (const [ref, rows] of titles) {
    occupied.set(ref, rows.join('、'))
  }
  return occupied
}

export async function contributionsForBot(
  bots: BotListItem[],
  currentBotId: string,
): Promise<PluginContributionsSnapshot> {
  const item = bots.find((row) => botIdOf(row) === currentBotId)
  const term = (item ? botWorkspaceDeviceOf(item) : '') || contributionsTerminal()
  if (currentBotId && term) return fetchPluginContributions(currentBotId, term)
  await refreshPluginContributions()
  return getPluginContributionsSnapshot()
}

export async function loadChannelSlotOptions(
  bots: BotListItem[],
  currentBotId: string,
  sessionId?: string,
): Promise<HostBotChannelSlotOption[]> {
  const snap = await contributionsForBot(bots, currentBotId)
  return loadSlotOptions(
    snap.channelSlots || [],
    slotAlsoBoundMap(bots, currentBotId, botChannelSlotsOf),
    sessionId,
  )
}

export async function loadWakeSlotOptions(
  bots: BotListItem[],
  currentBotId: string,
  sessionId?: string,
): Promise<HostBotChannelSlotOption[]> {
  const snap = await contributionsForBot(bots, currentBotId)
  return loadSlotOptions(
    snap.wakeSlots || [],
    slotAlsoBoundMap(bots, currentBotId, botWakeSlotsOf),
    sessionId,
  )
}

export async function loadLlmSlotOptions(
  bots: BotListItem[],
  currentBotId: string,
  sessionId?: string,
): Promise<HostBotChannelSlotOption[]> {
  const snap = await contributionsForBot(bots, currentBotId)
  return loadSlotOptions(
    snap.llmSlots || [],
    slotAlsoBoundMap(bots, currentBotId, (bot) => {
      const ref = botLlmSlotOf(bot)
      return ref ? [ref] : []
    }),
    sessionId,
  )
}
