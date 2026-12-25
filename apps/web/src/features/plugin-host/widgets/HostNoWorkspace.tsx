/**
 * 助手还没有工作区时的页面。
 * 新建云桌面，或给出本机 runtime 安装命令；机器记到这个助手上之后离开本页。
 */

import { useEffect, useRef, useState } from 'react'
import { Codicon, useToast } from '@/shared/ui'
import {
  botWorkspaceDeviceOf,
  fetchBot,
  migrateBotWorkspace,
  type BotListItem,
} from '../botListApi'
import { fetchHostTerminals } from '../hostTerminalsApi'
import { createCloudTerminal, createLocalTerminal } from '@/features/plugin-center/plugin-sdk'

type InstallCmds = { windows: string; mac: string; linux: string }

const installCache = new Map<string, Promise<InstallCmds>>()
const bindInflight = new Map<string, Promise<void>>()

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/** 安装页展示用的命令。同一助手在这次页面生命周期里只签发一张安装票。 */
function installCmdsFor(botId: string): Promise<InstallCmds> {
  const id = botId.trim()
  const cached = installCache.get(id)
  if (cached) return cached
  const pending = createLocalTerminal(id)
    .then((res) => ({
      windows: res.installCmds.windows,
      mac: res.installCmds.mac,
      linux: res.installCmds.linux,
    }))
    .catch((err: unknown) => {
      installCache.delete(id)
      throw err
    })
  installCache.set(id, pending)
  return pending
}

function commandRows(cmds: InstallCmds): Array<{ key: string; label: string; cmd: string }> {
  const unix = cmds.mac || cmds.linux
  const rows = [
    { key: 'windows', label: 'Windows', cmd: cmds.windows.trim() },
    { key: 'unix', label: 'macOS / Linux', cmd: unix.trim() },
  ].filter((row) => row.cmd)
  const plat =
    typeof navigator === 'undefined' ? '' : `${navigator.platform} ${navigator.userAgent}`
  if (/Win/i.test(plat)) return rows
  return rows.slice().reverse()
}

export function HostNoWorkspace({
  botId,
  botTitle,
  onBotReady,
}: {
  botId: string
  botTitle?: string
  onBotReady: (bot: BotListItem) => void
}) {
  const toast = useToast()
  const bot = botId.trim()
  const title = String(botTitle || '').trim()
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [statusError, setStatusError] = useState(false)
  const [cmds, setCmds] = useState<InstallCmds | null>(null)
  const [cmdsError, setCmdsError] = useState('')
  const readyRef = useRef(onBotReady)
  const toastRef = useRef(toast)
  readyRef.current = onBotReady
  toastRef.current = toast

  /** 把这台机器记到当前助手上。记完以助手记录上的设备号为准，主列据此离开安装页。 */
  async function bindWorkspace(deviceId: string, label: string) {
    const device = deviceId.trim()
    const name = label.trim()
    if (!bot || !device || !name) throw new Error('助手、设备与名称必填')
    const pending = bindInflight.get(bot)
    if (pending) return pending
    const run = (async () => {
      await migrateBotWorkspace(bot, device, name)
      const ready = await fetchBot(bot)
      if (botWorkspaceDeviceOf(ready) !== device) {
        throw new Error('工作区没有记到这个助手上')
      }
      readyRef.current(ready)
      toastRef.current.success('工作环境已就绪')
    })().finally(() => {
      if (bindInflight.get(bot) === run) bindInflight.delete(bot)
    })
    bindInflight.set(bot, run)
    return run
  }

  const bindRef = useRef(bindWorkspace)
  bindRef.current = bindWorkspace

  useEffect(() => {
    if (!bot) {
      setCmds(null)
      setCmdsError('')
      return
    }
    let cancelled = false
    setCmdsError('')
    void installCmdsFor(bot)
      .then((next) => {
        if (!cancelled) setCmds(next)
      })
      .catch((err: unknown) => {
        if (!cancelled) setCmdsError(errorText(err))
      })
    return () => {
      cancelled = true
    }
  }, [bot])

  // 本机安装命令在另一台电脑执行。终端列表出现新的本机设备后，用同一条绑定记到这个助手上。
  useEffect(() => {
    if (!bot) return
    let cancelled = false
    let seen: Set<string> | null = null
    const tick = async () => {
      const { terminals } = await fetchHostTerminals(bot)
      if (cancelled) return
      if (!seen) {
        seen = new Set(terminals.map((row) => row.id).filter(Boolean))
        return
      }
      const fresh = terminals.find(
        (row) => row.id && !seen!.has(row.id) && row.provisionedBy !== 'platform',
      )
      if (!fresh) return
      const label = (fresh.displayName || fresh.label || fresh.id).trim()
      try {
        await bindRef.current(fresh.id, label)
        seen.add(fresh.id)
      } catch (err) {
        const text = '接入工作环境失败：' + errorText(err)
        if (!cancelled) {
          setStatus(text)
          setStatusError(true)
        }
      }
    }
    void tick().catch((err: unknown) => {
      if (!cancelled) {
        setStatus(errorText(err))
        setStatusError(true)
      }
    })
    const timer = window.setInterval(() => {
      void tick().catch((err: unknown) => {
        if (!cancelled) {
          setStatus(errorText(err))
          setStatusError(true)
        }
      })
    }, 2000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [bot])

  async function copyCmd(cmd: string, label: string) {
    const text = cmd.trim()
    if (!text) {
      toast.error('命令为空')
      return
    }
    try {
      await navigator.clipboard.writeText(text)
      toast.success(`已复制 ${label} 安装命令`)
    } catch {
      toast.error('复制失败，请手动选中命令')
    }
  }

  async function onCreateCloud() {
    if (busy || !bot) return
    setBusy(true)
    setStatusError(false)
    setStatus('正在新建云桌面，第一次启动可能要一分钟。')
    try {
      const deviceId = (await createCloudTerminal(bot)).deviceId
      await bindWorkspace(deviceId, 'Ubuntu 云桌面')
      setStatus('')
    } catch (err) {
      const text = '新建云桌面失败：' + errorText(err)
      setStatus(text)
      setStatusError(true)
      toast.error(text)
    } finally {
      setBusy(false)
    }
  }

  const rows = cmds ? commandRows(cmds) : []
  const lead = title
    ? `为「${title}」新建一台云桌面，或在电脑上执行安装命令。`
    : '新建一台云桌面，或在电脑上执行安装命令。'

  return (
    <div className="host-home host-no-workspace">
      <h1 className="host-home-title">准备工作环境</h1>
      <p className="host-no-workspace-lead">{lead}</p>
      <ul className="host-home-list">
        <li>
          <button
            type="button"
            className="host-home-row"
            disabled={busy || !bot}
            onClick={() => void onCreateCloud()}
          >
            <span className="host-bot-rail-add-face" aria-hidden>
              <Codicon name="cloud" size={18} />
            </span>
            <span className="host-home-row-title">{busy ? '正在新建云桌面…' : '新建云桌面'}</span>
          </button>
        </li>
      </ul>
      {status ? (
        <p className={'host-no-workspace-status' + (statusError ? ' is-error' : '')} role="status">
          {status}
        </p>
      ) : null}
      <section className="host-no-workspace-install">
        <h2>安装 runtime</h2>
        <p className="host-no-workspace-lead">在要接入的电脑上执行对应系统的命令，上线后即可作为工作环境。</p>
        {bot && !cmds && !cmdsError ? <p className="host-no-workspace-lead">正在生成安装命令…</p> : null}
        {cmdsError ? <p className="host-no-workspace-lead">{cmdsError}</p> : null}
        {rows.map((row) => (
          <div className="host-no-workspace-cmd" key={row.key}>
            <div className="host-no-workspace-cmd-head">
              <span>{row.label}</span>
              <button type="button" className="host-no-workspace-copy" onClick={() => void copyCmd(row.cmd, row.label)}>
                复制
              </button>
            </div>
            <pre>{row.cmd}</pre>
          </div>
        ))}
      </section>
    </div>
  )
}
