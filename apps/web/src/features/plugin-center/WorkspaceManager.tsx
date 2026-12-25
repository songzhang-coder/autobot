/**
 * 远控设置：工作环境列表与管理（添加本机/云桌面、改名/解绑、打开远控）。
 * 助手绑定环境在新建/助手设置里选择；此处只维护账号下的机器列表。
 */
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { getCloudDesktopEnabled, subscribeCurrentAuthUser } from '@/shared/authRuntime'
import {
  createCloudTerminal,
  createLocalTerminal,
  ensureDesktop,
  listTerminals,
  openRemoteTerminal,
  renameTerminal,
  toast,
  unbindTerminal,
  updateTerminalRuntime,
} from './plugin-sdk'
import { contributionsBot } from '@/features/plugins/contributionHost'
import { useConfirm } from './ConfirmDialog'
import { DeskFleetPanel } from './DeskFleetPanel'
import { Linkify } from './Linkify'
import { Modal } from './Modal'
import {
  INSTALL_ORDER,
  canEnableDesktop,
  canOpenRemote,
  hasUbuntuCloud as detectUbuntuCloud,
  toTerminalRow,
  type InstallCmds,
  type TerminalRow,
} from './workspaceManagerModel'
import { workspaceFailureText } from './workspaceFailureText'
import { workspaceLoadFailureText } from './workspaceLoadFailureText'
import {
  detectRuntimePlatform,
  fetchRuntimeArtifactStatus,
  runtimeArtifactReadinessText,
  type RuntimeArtifactReadiness,
} from './runtimeArtifactStatus'

type WorkspaceManagerProps = {
  category: string
  title: string
  description: string
  /** 工作环境挂在助手上；未传时取当前插件页所属助手。 */
  botId?: string
}

export function WorkspaceManager({ category, title, description, botId = '' }: WorkspaceManagerProps) {
  const confirm = useConfirm()
  const bot = String(botId || '').trim() || contributionsBot()
  const [rows, setRows] = useState<TerminalRow[]>([])
  const [seeding, setSeeding] = useState(false)
  const [loading, setLoading] = useState(true)
    const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [loadError, setLoadError] = useState('')
  const [reloadNonce, setReloadNonce] = useState(0)
  const [menuId, setMenuId] = useState('')
  const [renameId, setRenameId] = useState('')
  const [renameValue, setRenameValue] = useState('')
    const [installOpen, setInstallOpen] = useState(false)
  const [artifactReadiness, setArtifactReadiness] = useState<RuntimeArtifactReadiness | null>(null)
  const [installCmds, setInstallCmds] = useState<InstallCmds>({
    windows: '',
    mac: '',
    linux: '',
    android: '',
  })
  const [addOpen, setAddOpen] = useState(false)
  const cloudDesktopEnabled = useSyncExternalStore(subscribeCurrentAuthUser, getCloudDesktopEnabled)

  const refresh = useCallback(async () => {
    const res = await listTerminals(bot)
    setSeeding(res.seeding === true)
    setRows((res.terminals || []).map((row) => toTerminalRow(row as Record<string, unknown>)))
  }, [bot])

    useEffect(() => {
    let cancelled = false
    setLoading(true)
    setLoadError('')
    void refresh()
      .then(() => {
        if (!cancelled) setLoadError('')
      })
      .catch((err: unknown) => {
        if (!cancelled) setLoadError(workspaceLoadFailureText(err))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [refresh, reloadNonce])

  useEffect(() => {
    const timer = window.setInterval(() => {
      void refresh().catch(() => undefined)
    }, seeding ? 2000 : 5000)
    return () => window.clearInterval(timer)
  }, [refresh, seeding])

  const hasUbuntuCloud = useMemo(() => detectUbuntuCloud(rows), [rows])

  async function openRemote(row: TerminalRow) {
    if (!canOpenRemote(row)) {
      toast('请先让该设备在线', 'error')
      return
    }
    try {
      await openRemoteTerminal(row.id, row.displayName)
    } catch (err) {
      toast(workspaceFailureText('打开远控', err), 'error')
    }
  }

  async function onEnableDesktop(row: TerminalRow) {
    setBusy(true)
    setError('')
    try {
      const force = row.capabilities.includes('rc2')
      const out = await ensureDesktop(row.id, force ? { force: true } : undefined)
      if (!out.rc2 && !force) {
        toast(out.message || '启用桌面未成功', 'error')
        return
      }
      toast(out.message || (force ? '桌面组件已更新' : '桌面已就绪'), 'success')
      await refresh()
      if (!force) await openRemote(row)
    } catch (err) {
      toast(workspaceFailureText('启用桌面', err), 'error')
    } finally {
      setBusy(false)
    }
  }

  async function onUpdateRuntime(row: TerminalRow) {
    if (!row.online) {
      toast('设备离线，无法更新', 'error')
      return
    }
    setBusy(true)
    setError('')
    setMenuId('')
    try {
      await updateTerminalRuntime(bot, row.id)
      toast(
        row.latestVersion
          ? `已通知客户端升级到 ${row.latestVersion}`
          : '已通知客户端升级',
        'success',
      )
      await refresh()
    } catch (err) {
      toast(workspaceFailureText('更新 runtime', err), 'error')
    } finally {
      setBusy(false)
    }
  }

  async function onUnbind(row: TerminalRow) {
    const ok = await confirm({
      title: '解绑工作环境',
      message:
        row.provisionedBy === 'platform'
          ? `解绑并拆除云桌面「${row.displayName}」？`
          : `从账号移除「${row.displayName}」？本机将清理安装。`,
      confirmLabel: '解绑',
    })
    if (!ok) return
    setBusy(true)
    setError('')
    try {
      await unbindTerminal(bot, row.id)
      toast('已解绑工作环境', 'success')
      await refresh()
    } catch (err) {
      setError(workspaceFailureText('解绑', err))
      void refresh().catch(() => undefined)
    } finally {
      setBusy(false)
      setMenuId('')
    }
  }

  async function submitRename() {
    const id = renameId.trim()
    const name = renameValue.trim()
    if (!id || !name) {
      toast('请输入工作环境名称', 'error')
      return
    }
    setBusy(true)
    setError('')
    try {
      await renameTerminal(bot, id, name)
      toast('已改名', 'success')
      setRenameId('')
      setRenameValue('')
      await refresh()
    } catch (err) {
      setError(workspaceFailureText('改名', err))
    } finally {
      setBusy(false)
    }
  }

    async function addLocal() {
    setAddOpen(false)
    setBusy(true)
    setError('')
    setInstallCmds({ windows: '', mac: '', linux: '', android: '' })
    setArtifactReadiness(null)
    setInstallOpen(true)
    const platform = detectRuntimePlatform()
    try {
      // 先只读检查制品，避免先创建设备令牌、复制命令后才发现 404。
      const status = await fetchRuntimeArtifactStatus(platform)
      setArtifactReadiness(runtimeArtifactReadinessText(status, platform))
      if (!status.available) return
      const res = await createLocalTerminal(bot)
      setInstallCmds(res.installCmds)
    } catch (err) {
      setError(workspaceFailureText('添加本机', err))
    } finally {
      setBusy(false)
    }
  }

  async function addCloud() {
    setAddOpen(false)
    if (hasUbuntuCloud) return
    setBusy(true)
    setError('')
    try {
      await createCloudTerminal(bot, 'ubuntu')
      toast('Ubuntu 云桌面已就绪', 'success')
      await refresh()
    } catch (err) {
      setError(workspaceFailureText('添加云桌面', err))
      void refresh().catch(() => undefined)
    } finally {
      setBusy(false)
    }
  }

  async function copyCmd(cmd: string, label: string) {
    const text = cmd.trim()
    if (!text) {
      toast('命令为空', 'error')
      return
    }
    try {
      await navigator.clipboard.writeText(text)
      toast(`已复制 ${label} 安装命令`, 'success')
    } catch {
      toast('复制失败，请手动选中命令', 'error')
    }
  }

  return (
    <div className="pc-setting is-modified">
      <div className="pc-setting-title">
        <span className="pc-setting-category">{category}: </span>
        {title}
      </div>
      {description ? (
        <div className="pc-setting-desc">
          <Linkify text={description} />
        </div>
      ) : null}
      <div className="pc-setting-control">
        <div className="pc-workspace-toolbar">
          <button
            type="button"
            className="pc-btn is-sm"
            disabled={busy || loading}
            onClick={() => setAddOpen((v) => !v)}
          >
            添加环境
          </button>
          {addOpen ? (
            <div className="pc-workspace-add-menu">
              <button type="button" className="pc-btn is-sm is-ghost" disabled={busy} onClick={() => void addLocal()}>
                添加本机
              </button>
              {cloudDesktopEnabled ? (
                <button
                  type="button"
                  className="pc-btn is-sm is-ghost"
                  disabled={busy || hasUbuntuCloud}
                  onClick={() => void addCloud()}
                >
                  {hasUbuntuCloud ? '已有 Ubuntu 云桌面' : '新建 Ubuntu 云桌面'}
                </button>
              ) : null}
            </div>
          ) : null}
        </div>
                {loadError ? (
          <div className="pc-setting-error-row">
            <p className="pc-setting-error" role="alert">
              {loadError}
            </p>
            <button
              type="button"
              className="pc-btn is-sm"
              disabled={loading}
              onClick={() => setReloadNonce((n) => n + 1)}
            >
              {loading ? '重试中…' : '重试加载'}
            </button>
          </div>
        ) : null}
        {loading && !rows.length ? <p className="pc-setting-hint">加载中…</p> : null}
        {cloudDesktopEnabled && seeding && !rows.length ? (
          <p className="pc-setting-hint">正在准备云桌面…首次登录会自动创建一台。</p>
        ) : null}
        {!loading && !loadError && !rows.length && !(cloudDesktopEnabled && seeding) ? (
          <p className="pc-setting-hint">
            {cloudDesktopEnabled
              ? '还没有工作环境。点「添加环境」新建云桌面或添加本机，再去新建助手时选择。'
              : '还没有工作环境。点「添加环境」→「添加本机」，按提示在目标机器执行 runtime 安装命令，上线后再新建助手时选择。'}
          </p>
        ) : null}
        {rows.length ? (
          <ul className="pc-list pc-workspace-list">
            {rows.map((row) => (
              <li key={row.id} className="pc-list-row pc-workspace-row">
                <span
                  className={'pc-workspace-dot' + (row.online ? ' is-on' : '')}
                  title={row.online ? '在线' : '离线'}
                  aria-label={row.online ? '在线' : '离线'}
                />
                <span className="pc-list-label">
                  <strong>{row.displayName}</strong>
                  {row.os ? <span className="pc-workspace-meta">{row.os}</span> : null}
                  {row.version ? (
                    <span className="pc-workspace-meta" title={row.latestVersion ? `网关 ${row.latestVersion}` : undefined}>
                      v{row.version}
                      {row.updateAvailable ? ' · 可更新' : ''}
                    </span>
                  ) : null}
                </span>
                <span className="pc-list-actions">
                  {canOpenRemote(row) ? (
                    <button
                      type="button"
                      className="pc-btn is-sm is-ghost"
                      disabled={busy}
                      onClick={() => void openRemote(row)}
                    >
                      打开远控
                    </button>
                  ) : null}
                  {row.updateAvailable && row.online ? (
                    <button
                      type="button"
                      className="pc-btn is-sm is-ghost"
                      disabled={busy}
                      onClick={() => void onUpdateRuntime(row)}
                    >
                      更新
                    </button>
                  ) : null}
                  <button
                    type="button"
                    className="pc-btn is-sm is-ghost"
                    disabled={busy}
                    onClick={() => setMenuId(menuId === row.id ? '' : row.id)}
                  >
                    更多
                  </button>
                </span>
                {menuId === row.id ? (
                  <div className="pc-workspace-menu">
                    <button
                      type="button"
                      className="pc-btn is-sm is-ghost"
                      onClick={() => {
                        setMenuId('')
                        setRenameId(row.id)
                        setRenameValue(row.displayName)
                      }}
                    >
                      改名
                    </button>
                    {canEnableDesktop(row) ? (
                      <button
                        type="button"
                        className="pc-btn is-sm is-ghost"
                        disabled={busy}
                        onClick={() => {
                          setMenuId('')
                          void onEnableDesktop(row)
                        }}
                      >
                        {row.capabilities.includes('rc2') ? '更新桌面组件' : '启用桌面远控'}
                      </button>
                    ) : null}
                    {row.online ? (
                      <button
                        type="button"
                        className="pc-btn is-sm is-ghost"
                        disabled={busy}
                        onClick={() => void onUpdateRuntime(row)}
                      >
                        {row.updateAvailable
                          ? `更新到 ${row.latestVersion || '最新'}`
                          : '检查更新'}
                      </button>
                    ) : null}
                    <button
                      type="button"
                      className="pc-btn is-sm is-ghost is-danger-ghost"
                      disabled={busy}
                      onClick={() => void onUnbind(row)}
                    >
                      解绑
                    </button>
                  </div>
                ) : null}
              </li>
            ))}
          </ul>
        ) : null}
      </div>
      {error ? (
        <p className="pc-setting-error" role="alert">
          {error}
        </p>
      ) : null}

      {renameId ? (
        <Modal
          title="改名工作环境"
          onClose={() => {
            if (busy) return
            setRenameId('')
            setRenameValue('')
          }}
          locked={busy}
          footer={
            <>
              <button
                type="button"
                className="pc-btn is-ghost"
                disabled={busy}
                onClick={() => {
                  setRenameId('')
                  setRenameValue('')
                }}
              >
                取消
              </button>
              <button type="button" className="pc-btn is-primary" disabled={busy} onClick={() => void submitRename()}>
                {busy ? '保存中…' : '保存'}
              </button>
            </>
          }
        >
          <label className="pc-field">
            <span className="pc-field-label">名称</span>
            <input
              className="pc-input"
              autoFocus
              value={renameValue}
              onChange={(e) => setRenameValue(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void submitRename()
                }
              }}
            />
          </label>
        </Modal>
      ) : null}

      {installOpen ? (
        <Modal
          title="添加本机"
          onClose={() => setInstallOpen(false)}
          footer={
            <button type="button" className="pc-btn is-primary" onClick={() => setInstallOpen(false)}>
              关闭
            </button>
          }
        >
                    <p className="pc-field-desc">
            复制对应系统命令，在目标机执行后上线。Android 请安装 autobot App（设置里开远控），上线后只作远控调试。
          </p>
          {artifactReadiness ? (
            <p
              className={artifactReadiness.state === 'missing' || artifactReadiness.state === 'error' ? 'pc-error' : 'pc-field-desc'}
              role={artifactReadiness.state === 'missing' || artifactReadiness.state === 'error' ? 'alert' : 'status'}
            >
              {artifactReadiness.text}
            </p>
          ) : null}
          {INSTALL_ORDER.some((row) => installCmds[row.key].trim()) ? (
            <div className="pc-workspace-install">
              {INSTALL_ORDER.filter((row) => installCmds[row.key].trim()).map((row) => (
                <div className="pc-workspace-install-block" key={row.key}>
                  <div className="pc-workspace-install-head">
                    <span>{row.label}</span>
                    <button
                      type="button"
                      className="pc-btn is-sm is-ghost"
                      onClick={() => void copyCmd(installCmds[row.key], row.label)}
                    >
                      复制
                    </button>
                  </div>
                  <pre className="pc-workspace-install-cmd">{installCmds[row.key]}</pre>
                </div>
              ))}
            </div>
          ) : null}
        </Modal>
      ) : null}
      <DeskFleetPanel />
    </div>
  )
}
