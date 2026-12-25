/**
 * 终端列表与远控相关 API（工作环境挂在助手本尊上，无全局「当前」）。
 */

import { parseApiResponse } from '@/shared/api'

export type HostTerminalRow = {
  id: string
  kind: string
  displayName: string
  label: string
  hostname?: string
  os?: string
  provisionedBy: string
  platformFlavor?: string
  lastSeen?: string
  online: boolean
  workspaceOk: boolean
  /** 设备登记能力；含 rc2 时远控出画，否则页签回退工作环境 PTY。 */
  capabilities?: string[]
  version?: string
  latestVersion?: string
  updateAvailable?: boolean
}

/** 在线且可作工作空间，或仅有 rc2 的远控调试机，都可打开远控页签。 */
export function canOpenRemote(row: HostTerminalRow): boolean {
  if (!row.online) return false
  if (row.workspaceOk) return true
  return (row.capabilities || []).includes('rc2')
}

/** 在线 Linux 且 runtime 声明 desktop：可启用或强制更新桌面装配。 */
export function canEnableDesktop(row: HostTerminalRow): boolean {
  if (!row.online || !row.workspaceOk) return false
  const caps = row.capabilities || []
  if (!caps.includes('desktop')) return false
  const os = String(row.os || '').toLowerCase()
  return os.includes('linux') || os === ''
}

/** 在指定工作环境按需拉起/复用虚拟桌面；force 时强制重同步装配载荷。 */
export async function ensureDesktopRemote(
  deviceId: string,
  opts?: { force?: boolean },
): Promise<{
  deviceId: string
  display: string
  rc2: boolean
  owned: boolean
  message: string
}> {
  const id = String(deviceId || '').trim()
  if (!id) throw new Error('deviceId 必填')
  const body = await parseApiResponse<{
    deviceId?: string
    display?: string
    rc2?: boolean
    owned?: boolean
    message?: string
  }>(
    await fetch('/api/runtime/desktop/ensure', {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ deviceId: id, force: opts?.force === true }),
    }),
  )
  return {
    deviceId: String(body?.deviceId || id).trim() || id,
    display: String(body?.display || '').trim(),
    rc2: body?.rc2 === true,
    owned: body?.owned === true,
    message: String(body?.message || '').trim(),
  }
}

export type HostTerminalsResult = {
  terminals: HostTerminalRow[]
  seeding: boolean
}

/** 拉取这个助手的终端列表。 */
export async function fetchHostTerminals(botId: string): Promise<HostTerminalsResult> {
  const bot = String(botId || '').trim()
  if (!bot) throw new Error('bot 必填')
  return fetchTerminalRows('/api/runtime/terminals?bot=' + encodeURIComponent(bot))
}

/** 账号级旧入口：还没有选定助手的场景（如首次新建助手前）仍按账号列全部终端。 */
export async function fetchAccountTerminals(): Promise<HostTerminalsResult> {
  return fetchTerminalRows('/api/runtime/terminals')
}

async function fetchTerminalRows(path: string): Promise<HostTerminalsResult> {
  const body = await parseApiResponse<{
    terminals?: HostTerminalRow[]
    seeding?: boolean
  }>(
    await fetch(path, {
      cache: 'no-store',
      credentials: 'include',
    }),
  )
  const rows = Array.isArray(body?.terminals) ? body.terminals : []
  return {
    terminals: rows.map((row) => {
      const id = String(row.id || '').trim()
      const displayName = String(row.displayName || row.label || id).trim() || id
      const capabilities = Array.isArray(row.capabilities)
        ? row.capabilities.map((c) => String(c || '').trim()).filter(Boolean)
        : undefined
      return {
        id,
        kind: String(row.kind || '').trim(),
        displayName,
        label: String(row.label || displayName).trim() || displayName,
        hostname: String(row.hostname || '').trim() || undefined,
        os: String(row.os || '').trim() || undefined,
        provisionedBy: String(row.provisionedBy || '').trim(),
        platformFlavor: String(row.platformFlavor || '').trim() || undefined,
        lastSeen: String(row.lastSeen || '').trim() || undefined,
        online: !!row.online,
        workspaceOk: !!row.workspaceOk,
        capabilities,
        version: String(row.version || '').trim() || undefined,
        latestVersion: String(row.latestVersion || '').trim() || undefined,
        updateAvailable: row.updateAvailable === true,
      }
    }),
    seeding: body?.seeding === true,
  }
}
