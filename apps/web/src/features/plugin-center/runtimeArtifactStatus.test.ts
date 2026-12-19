import { describe, expect, it } from 'bun:test'
import {
  detectRuntimePlatform,
  fetchRuntimeArtifactStatus,
  runtimeArtifactGuidance,
  runtimeArtifactInstallCommand,
  runtimeArtifactReadinessText,
  runtimeArtifactVerifyCommand,
  runtimeArtifactVersionNotice,
} from './runtimeArtifactStatus'

describe('runtimeArtifactStatus', () => {
  it('detects common browser platforms', () => {
    expect(detectRuntimePlatform({ userAgent: 'Mozilla/5.0 (X11; Linux x86_64)' })).toEqual({ os: 'linux', arch: 'x64' })
    expect(detectRuntimePlatform({ userAgent: 'Mozilla/5.0 (X11; Linux aarch64)' })).toEqual({ os: 'linux', arch: 'arm64' })
    expect(detectRuntimePlatform({ userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)' })).toEqual({ os: 'darwin', arch: 'arm64' })
    expect(detectRuntimePlatform({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)' })).toEqual({ os: 'darwin', arch: 'arm64' })
    expect(detectRuntimePlatform({ userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)' })).toEqual({ os: 'windows', arch: 'x64' })
    expect(detectRuntimePlatform({ userAgent: 'Mozilla/5.0 (Linux; Android 14; Pixel 8)' })).toEqual({ os: 'android', arch: 'arm64' })
    expect(detectRuntimePlatform(undefined)).toEqual({ os: 'linux', arch: 'x64' })
  })

  it('reports available when version is present', async () => {
    const calls: string[] = []
    const status = await fetchRuntimeArtifactStatus(
      { os: 'linux', arch: 'x64' },
      (async (input: RequestInfo | URL) => {
        calls.push(String(input))
        return new Response(JSON.stringify({ ok: true, version: '0.2.19', artifact: 'autoai-runtime-linux-x64' }), { status: 200 })
      }) as typeof fetch,
    )
    expect(status).toEqual({ available: true, version: '0.2.19', detail: 'autoai-runtime-linux-x64' })
    expect(calls[0]).toBe('/api/runtime/version?os=linux&arch=x64')
  })

  it('reports missing when version is empty or request fails', async () => {
    const empty = await fetchRuntimeArtifactStatus(
      { os: 'darwin', arch: 'arm64' },
      (async () => new Response(JSON.stringify({ ok: true, version: '' }), { status: 200 })) as typeof fetch,
    )
    expect(empty.available).toBe(false)
    expect(empty.version).toBe('')

    const httpError = await fetchRuntimeArtifactStatus(
      { os: 'windows', arch: 'x64' },
      (async () => new Response('nope', { status: 503 })) as typeof fetch,
    )
    expect(httpError.available).toBe(false)
    expect(httpError.detail).toBe('HTTP 503')
    expect(httpError.error).toBe('HTTP 503')

    const thrown = await fetchRuntimeArtifactStatus(
      { os: 'linux', arch: 'x64' },
      (async () => { throw new Error('network down') }) as typeof fetch,
    )
    expect(thrown.available).toBe(false)
    expect(thrown.detail).toBe('network down')
    expect(thrown.error).toBe('network down')
  })

  it('distinguishes artifact query failures from a genuinely missing artifact', () => {
    const target = { os: 'linux' as const, arch: 'x64' }
    const gatewayDown = runtimeArtifactReadinessText({ available: false, version: '', detail: 'HTTP 503', error: 'HTTP 503' }, target)
    expect(gatewayDown.state).toBe('error')
    expect(gatewayDown.text).toContain('无法确认')
    expect(gatewayDown.text).toContain('503')
    expect(gatewayDown.text).not.toContain('bun run build:runtime')
    expect(gatewayDown.text).not.toContain('curl -fsSL')

    const offline = runtimeArtifactReadinessText({ available: false, version: '', detail: 'network down', error: 'network down' }, target)
    expect(offline.state).toBe('error')
    expect(offline.text).toContain('无法连接网关')
    expect(offline.text).not.toContain('bun run build:runtime')
  })

  it('describes how to provide a missing artifact without leaking tokens', () => {
    const text = runtimeArtifactGuidance({ os: 'linux', arch: 'x64' })
    expect(text).toContain('autoai-runtime-linux-x64')
    expect(text).toContain('bun run build:runtime')
    expect(text).toContain('https://github.com/songzhang-coder/autobot/releases/latest/download/autoai-runtime-linux-x64')
    expect(text).toContain('.ws-agents/runtime-artifacts/')
    expect(text).toContain('mkdir -p .ws-agents/runtime-artifacts')
    expect(text).toContain('curl -fsSL https://github.com/songzhang-coder/autobot/releases/latest/download/autoai-runtime-linux-x64')
    expect(text).toContain('.ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json')
    expect(text).not.toContain('token=')

        const win = runtimeArtifactGuidance({ os: 'windows', arch: 'x64' })
    expect(win).toContain('autoai-runtime-windows-x64.exe')
    expect(win).toContain('autoai-runtime-windows-x64.exe.json')
    expect(win).toContain('.ws-agents/runtime-artifacts/autoai-runtime-windows-x64.exe')
  })

  it('adds SHA256 verification commands per platform', () => {
    const linux = runtimeArtifactVerifyCommand({ os: 'linux', arch: 'x64' })
    expect(linux).toContain('sha256sum autoai-runtime-linux-x64')
    expect(linux).toContain('sed -n')
    expect(linux).toContain('SHA256 OK')
    expect(linux).toContain('\\([0-9a-f]*\\)')
    expect(linux).toContain('\\1/p')
    expect(linux).toContain('.ws-agents/runtime-artifacts')

    const darwin = runtimeArtifactVerifyCommand({ os: 'darwin', arch: 'arm64' })
    expect(darwin).toContain('shasum -a 256 autoai-runtime-darwin-arm64')
    expect(darwin).not.toContain('sha256sum')

    const win = runtimeArtifactVerifyCommand({ os: 'windows', arch: 'x64' })
    expect(win).toContain('Get-FileHash .\\autoai-runtime-windows-x64.exe -Algorithm SHA256')
    expect(win).toContain('ConvertFrom-Json')
    expect(win).toContain('.sha256')
    expect(win).not.toContain('sha256sum')

    for (const cmd of [linux, darwin, win]) expect(cmd).not.toContain('token=')

    const guide = runtimeArtifactGuidance({ os: 'darwin', arch: 'arm64' })
    expect(guide).toContain('校验 SHA256')
    expect(guide).toContain('shasum -a 256 autoai-runtime-darwin-arm64')
  })

  it('offers one copy-paste download plus SHA256 verification command', () => {
    const linux = runtimeArtifactInstallCommand({ os: 'linux', arch: 'x64' })
    expect(linux).toContain('mkdir -p .ws-agents/runtime-artifacts')
    expect(linux).toContain('curl -fsSL https://github.com/songzhang-coder/autobot/releases/latest/download/autoai-runtime-linux-x64 -o .ws-agents/runtime-artifacts/autoai-runtime-linux-x64')
    expect(linux).toContain('curl -fsSL https://github.com/songzhang-coder/autobot/releases/latest/download/autoai-runtime-linux-x64.json -o .ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json')
    expect(linux).toContain('(cd .ws-agents/runtime-artifacts')
    expect(linux).toContain('sha256sum autoai-runtime-linux-x64')
    expect(linux).toContain('SHA256 OK')
    expect(linux).not.toContain('token=')

    const darwin = runtimeArtifactInstallCommand({ os: 'darwin', arch: 'arm64' })
    expect(darwin).toContain('shasum -a 256 autoai-runtime-darwin-arm64')
    expect(darwin).not.toContain('sha256sum')

    const win = runtimeArtifactInstallCommand({ os: 'windows', arch: 'x64' })
    expect(win).toContain('New-Item -ItemType Directory -Force .ws-agents/runtime-artifacts')
    expect(win).toContain('Invoke-WebRequest -Uri https://github.com/songzhang-coder/autobot/releases/latest/download/autoai-runtime-windows-x64.exe -OutFile .ws-agents/runtime-artifacts/autoai-runtime-windows-x64.exe')
    expect(win).toContain('Get-FileHash .ws-agents/runtime-artifacts/autoai-runtime-windows-x64.exe -Algorithm SHA256')
    expect(win).toContain('ConvertFrom-Json')
    for (const cmd of [linux, darwin, win]) expect(cmd).not.toContain('token=')

    const guide = runtimeArtifactGuidance({ os: 'linux', arch: 'x64' })
    expect(guide).toContain('整段命令')
    expect(guide).toContain(linux)
  })

  it('turns artifact status into checking/ready/missing copy', () => {
    const target = { os: 'linux' as const, arch: 'x64' as const }
    expect(runtimeArtifactReadinessText(null, target)).toEqual({
      state: 'checking',
      text: '正在检查 linux/x64 的 runtime 制品…',
    })
    expect(
      runtimeArtifactReadinessText({ available: true, version: '0.2.23', detail: 'autoai-runtime-linux-x64' }, target),
    ).toEqual({
      state: 'ready',
      text: 'runtime 制品已就绪（autoai-runtime-linux-x64，v0.2.23），复制命令后可在目标机安装。',
    })
    expect(runtimeArtifactReadinessText({ available: true, version: '', detail: '' }, target).text).toContain('版本未知')
    const missing = runtimeArtifactReadinessText({ available: false, version: '', detail: 'HTTP 404' }, target)
    expect(missing.state).toBe('missing')
    expect(missing.text).toContain('bun run build:runtime')
    expect(missing.text).not.toContain('token=')
  })

    it('turns runtime check auth failures into a re-login hint', () => {
    const target = { os: 'linux' as const, arch: 'x64' as const }
    const out = runtimeArtifactReadinessText(
      { available: false, version: '', detail: 'HTTP 401', error: 'HTTP 401' },
      target,
    )
    expect(out.state).toBe('error')
    expect(out.text).toContain('登录状态已失效')
    expect(out.text).toContain('重新登录')
  })

  it('explains that HTTP 404 means the gateway is too old for artifact status', () => {
    const target = { os: 'linux' as const, arch: 'x64' as const }
    const out = runtimeArtifactReadinessText(
      { available: false, version: '', detail: 'HTTP 404', error: 'HTTP 404' },
      target,
    )
    expect(out.state).toBe('error')
    expect(out.text).toContain('当前网关不支持')
    expect(out.text).toContain('升级')
    expect(out.text).toContain('build:runtime')
  })

  it('warns when the runtime artifact version differs from the gateway version', () => {
    const stale = runtimeArtifactVersionNotice({
      available: true,
      version: '0.2.32',
      detail: 'autoai-runtime-linux-x64',
      gatewayVersion: '0.2.33',
    })
    expect(stale).toContain('0.2.32')
    expect(stale).toContain('0.2.33')
    expect(stale).toContain('不一致')
    expect(stale).toContain('build:runtime')
  })

  it('stays quiet when versions match or the gateway version is unknown', () => {
    expect(runtimeArtifactVersionNotice({ available: true, version: '0.2.33', detail: 'x', gatewayVersion: '0.2.33' })).toBe('')
    expect(runtimeArtifactVersionNotice({ available: true, version: '0.2.33', detail: 'x' })).toBe('')
    expect(runtimeArtifactVersionNotice({ available: true, version: '', detail: 'x', gatewayVersion: '0.2.33' })).toBe('')
    expect(runtimeArtifactVersionNotice(null)).toBe('')
  })

  it('appends the stale-artifact warning to the ready copy', () => {
    const target = { os: 'linux' as const, arch: 'x64' as const }
    const ready = runtimeArtifactReadinessText(
      { available: true, version: '0.2.32', detail: 'autoai-runtime-linux-x64', gatewayVersion: '0.2.33' },
      target,
    )
    expect(ready.state).toBe('ready')
    expect(ready.text).toContain('runtime 制品已就绪')
    expect(ready.text).toContain('不一致')
  })
})
