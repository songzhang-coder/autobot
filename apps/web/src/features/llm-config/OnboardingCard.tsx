import { useEffect, useRef, useState } from 'react'
import { getLLMStatus, type LLMStatus } from './api'
import { createLocalTerminal } from '@/features/plugin-center/plugin-sdk'
import { fetchHostTerminals } from '@/features/plugin-host/hostTerminalsApi'
import {
  detectRuntimePlatform,
  fetchRuntimeArtifactStatus,
  runtimeArtifactReadinessText,
} from '@/features/plugin-center/runtimeArtifactStatus'
import { localInstallFailureText } from './localInstallFailureText'
import { createTerminalOnlineProbe, type TerminalOnlineProbe } from './onboardingTerminalProbe'
import {
  copyCommandHint,
  modelStatusStepText,
  probeStoppedHint,
  probeTimeoutHint,
  PROBE_REPROBE_LABEL,
} from './onboardingHints'
import './model-settings.css'

export const LOCAL_INSTALL_SAFETY_NOTE =
  '如果要在运行网关的同一台机器上执行安装命令，建议先阅读脚本头部并追加 --no-restart（只更新二进制/配置，不停止或重启现有 runtime，避免重启宿主 runtime）；命令包含一次性设备令牌，请勿粘贴到公开 Issue、日志或聊天记录。'

type OnboardingCardProps = {
  onOpenModelSettings: () => void
  onCreateAssistant: () => void
  onDismiss: () => void
}

/** 无助手空工作台的三步引导：不阻塞，可关闭；模型设置与新建助手直达。 */
export function OnboardingCard({ onOpenModelSettings, onCreateAssistant, onDismiss }: OnboardingCardProps) {
  const [status, setStatus] = useState<LLMStatus | null>(null)
  const [statusFailed, setStatusFailed] = useState(false)
  const [statusNonce, setStatusNonce] = useState(0)
  const [addingLocal, setAddingLocal] = useState(false)
  const [installError, setInstallError] = useState('')
  const [artifactWarning, setArtifactWarning] = useState('')
  const [installCmds, setInstallCmds] = useState<{ label: string; cmd: string }[] | null>(null)
    const [probeStatus, setProbeStatus] = useState<'idle' | 'probing' | 'online' | 'timeout' | 'stopped'>('idle')
  const [copyNotice, setCopyNotice] = useState<{ label: string; ok: boolean } | null>(null)
  const probeRef = useRef<TerminalOnlineProbe | null>(null)
  // 模型状态实时：每 5 秒只读刷新，窗口回到前台时立即刷新；
  // 在设置页配好默认模型后，这里无需刷新页面就会变成「已配置，可跳过」。
  useEffect(() => {
    let cancelled = false
    const load = () => {
      getLLMStatus()
        .then((next) => {
          if (!cancelled) {
            setStatus(next)
            setStatusFailed(false)
          }
        })
        .catch(() => {
          if (!cancelled) setStatusFailed(true)
        })
    }
    void load()
    const timer = window.setInterval(load, 5000)
    const onFocus = () => void load()
    window.addEventListener('focus', onFocus)
    return () => {
      cancelled = true
      window.clearInterval(timer)
      window.removeEventListener('focus', onFocus)
    }
  }, [statusNonce])

  const stopProbe = () => {
    probeRef.current?.stop()
    probeRef.current = null
  }

  const startProbe = () => {
    stopProbe()
    setProbeStatus('probing')
    const probe = createTerminalOnlineProbe({
      fetchTerminals: fetchHostTerminals,
      onOnline: () => {
        if (probeRef.current !== probe) return
        probeRef.current = null
        setProbeStatus('online')
      },
      onTimeout: () => {
        if (probeRef.current !== probe) return
        probeRef.current = null
        setProbeStatus('timeout')
      },
    })
    probeRef.current = probe
    probe.start()
  }

  useEffect(() => () => stopProbe(), [])

  const addLocalMachine = async () => {
    if (addingLocal) return
    setAddingLocal(true)
    setInstallError('')
    setArtifactWarning('')
    stopProbe()
    setProbeStatus('idle')
    try {
      const platform = detectRuntimePlatform()
      const status = await fetchRuntimeArtifactStatus(platform)
      if (!status.available) {
        setInstallCmds(null)
        setArtifactWarning(runtimeArtifactReadinessText(status, platform).text)
        return
      }
      const res = await createLocalTerminal()
      setInstallCmds([
        { label: 'Linux', cmd: res.installCmds.linux },
        { label: 'macOS', cmd: res.installCmds.mac },
        { label: 'Windows', cmd: res.installCmds.windows },
      ].filter((row) => row.cmd))
      startProbe()
    } catch (err) {
      setInstallError(localInstallFailureText(err))
    } finally {
      setAddingLocal(false)
    }
  }

    const copyInstallCmd = async (label: string, cmd: string) => {
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable')
      await navigator.clipboard.writeText(cmd)
      setCopyNotice({ label, ok: true })
    } catch {
      setCopyNotice({ label, ok: false })
    }
  }

  const dismissCard = () => {
    stopProbe()
    onDismiss()
  }

  const modelReady = Boolean(status?.configured)
  const modelStatus = modelStatusStepText(status, statusFailed)
  const modelLabel = modelStatus.text

  return (
    <section className="llm-onboarding" aria-label="首次使用引导">
      <div className="llm-onboarding-head">
        <div>
          <h2 className="llm-onboarding-title">三步开始使用 autobot</h2>
          <p className="llm-onboarding-desc">按顺序完成即可发出第一条消息；已有默认模型可跳过第 1 步。</p>
        </div>
        <button type="button" className="pc-btn is-ghost is-sm" onClick={dismissCard} aria-label="关闭首次使用引导">
          关闭
        </button>
      </div>
      <ol className="llm-onboarding-steps">
        <li className="llm-onboarding-step">
          <span className="llm-step-no" aria-hidden>
            1
          </span>
          <div className="llm-step-body">
            <strong>配置模型</strong>
            <span className="llm-step-note">{modelLabel}</span>
          </div>
          {modelStatus.canRetry ? (
            <button
              type="button"
              className="pc-btn is-sm is-ghost"
              onClick={() => setStatusNonce((n) => n + 1)}
            >
              重试
            </button>
          ) : null}
          <button type="button" className="pc-btn is-sm" onClick={onOpenModelSettings}>
            {modelReady ? '查看模型设置' : '配置模型'}
          </button>
        </li>
        <li className="llm-onboarding-step">
          <span className="llm-step-no" aria-hidden>
            2
          </span>
          <div className="llm-step-body">
            <strong>添加工作环境并新建助手</strong>
            <span className="llm-step-note">本机/SSH 点「添加本机」拿安装命令；有 Docker 也可新建云桌面</span>
          </div>
          <button type="button" className="pc-btn is-sm" disabled={addingLocal} onClick={() => void addLocalMachine()}>
            {addingLocal ? '生成中…' : '添加本机'}
          </button>
          <button type="button" className="pc-btn is-sm" onClick={onCreateAssistant}>
            新建助手
          </button>
        </li>
        <li className="llm-onboarding-step">
          <span className="llm-step-no" aria-hidden>
            3
          </span>
          <div className="llm-step-body">
            <strong>发第一条消息</strong>
            <span className="llm-step-note">打开助手会话，输入消息并发送即可</span>
          </div>
        </li>
      </ol>
      {artifactWarning ? (
        <p className="pc-error" role="alert">
          {artifactWarning}
        </p>
      ) : null}
      {installError ? (
        <p className="pc-error" role="alert">
          {installError}
        </p>
      ) : null}
      {installCmds ? (
        <div className="llm-onboarding-install">
          <p className="llm-install-safety">{LOCAL_INSTALL_SAFETY_NOTE}</p>
          {installCmds.map((row) => (
            <div className="llm-install-row" key={row.label}>
              <div className="llm-install-head">
                <span>{row.label}</span>
                                <button
                  type="button"
                  className="pc-btn is-sm"
                  onClick={() => void copyInstallCmd(row.label, row.cmd)}
                >
                  复制
                </button>
              </div>
              <pre className="llm-install-cmd">{row.cmd}</pre>
            </div>
                    ))}
          {copyNotice ? (
            <p className={`llm-onboarding-copy ${copyNotice.ok ? 'is-online' : 'is-warn'}`} role="status">
              {copyCommandHint(copyNotice.label, copyNotice.ok)}
            </p>
          ) : null}
          {probeStatus === 'probing' ? (
            <p className="llm-onboarding-probe" role="status">
              正在等待设备上线…（每 3 秒只读检查）
              <button
                type="button"
                className="pc-btn is-sm is-ghost"
                aria-label="停止检测设备上线"
                onClick={() => {
                  stopProbe()
                  setProbeStatus('stopped')
                }}
              >
                停止检测
              </button>
            </p>
          ) : null}
          {probeStatus === 'online' ? (
            <p className="llm-onboarding-probe is-online" role="status">
              已检测到设备上线，可以新建助手了
            </p>
          ) : null}
          {probeStatus === 'timeout' || probeStatus === 'stopped' ? (
            <p className="llm-onboarding-probe is-warn" role="status">
                            {probeStatus === 'timeout' ? probeTimeoutHint() : probeStoppedHint()}
              <button
                type="button"
                className="pc-btn is-sm is-ghost"
                onClick={startProbe}
              >
                {PROBE_REPROBE_LABEL}
              </button>
            </p>
          ) : null}
          <div className="llm-install-actions">
            <button type="button" className="pc-btn is-sm is-primary" onClick={onCreateAssistant}>
              {probeStatus === 'online' ? '去新建助手' : '我已执行，去新建助手'}
            </button>
          </div>
        </div>
      ) : null}
    </section>
  )
}
