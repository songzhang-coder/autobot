/**
 * 「添加本机」前的只读 runtime 制品检测：查询网关目标平台的 runtime 版本，
 * 避免用户复制安装命令后才发现 runtime binary not found。只读，不创建设备/令牌。
 */

export type RuntimePlatform = {
  os: 'linux' | 'darwin' | 'windows' | 'android'
  arch: 'x64' | 'arm64'
}

export type RuntimeArtifactStatus = {
  available: boolean
  version: string
  detail: string
  /** 查询本身失败（网络/鉴权/5xx）时的原因；与「制品确实缺失」区分。 */
  error?: string
  /** 当前网关构建版本；用于提示 runtime 制品是否落后于网关（服务端未注入时缺省）。 */
  gatewayVersion?: string
}

type NavigatorLike = { userAgent?: string; platform?: string }

/** 从浏览器环境推断当前平台；无法判断时按 linux/x64 处理（网关常见宿主）。 */
export function detectRuntimePlatform(nav: NavigatorLike | undefined = typeof navigator === 'undefined' ? undefined : navigator): RuntimePlatform {
  const ua = String(nav?.userAgent || '').toLowerCase()
  const platform = String(nav?.platform || '').toLowerCase()
  if (ua.includes('android')) return { os: 'android', arch: 'arm64' }
  const arm = ua.includes('aarch64') || ua.includes('arm64') || platform.includes('arm')
  if (ua.includes('windows') || platform.includes('win')) return { os: 'windows', arch: arm ? 'arm64' : 'x64' }
  if (ua.includes('mac os') || ua.includes('macintosh') || platform.includes('mac')) {
    return { os: 'darwin', arch: 'arm64' }
  }
  return { os: 'linux', arch: arm ? 'arm64' : 'x64' }
}

/** 只读查询 `/api/runtime/version`；version 非空才认为制品可用。 */
export async function fetchRuntimeArtifactStatus(
  target: RuntimePlatform,
  fetchImpl: typeof fetch = fetch,
): Promise<RuntimeArtifactStatus> {
  const query = `os=${encodeURIComponent(target.os)}&arch=${encodeURIComponent(target.arch)}`
  try {
    const res = await fetchImpl(`/api/runtime/version?${query}`, {
      credentials: 'include',
      cache: 'no-store',
    })
    if (!res.ok) {
      return { available: false, version: '', detail: `HTTP ${res.status}`, error: `HTTP ${res.status}` }
    }
    const body = (await res.json()) as Record<string, unknown>
    const version = String(body?.version || '').trim()
    const gatewayVersion = String(body?.gatewayVersion || '').trim()
    return {
      available: version !== '',
      version,
      detail: String(body?.artifact || '').trim(),
      ...(gatewayVersion ? { gatewayVersion } : {}),
    }
  } catch (err) {
    const detail = err instanceof Error ? err.message : String(err)
    return { available: false, version: '', detail, error: detail }
  }
}

/**
 * 下载后校验制品 SHA256 的命令；期望值取自 Release 同名 `.json`（`sha256` 字段）。
 * Linux 用 sha256sum、macOS 用 shasum -a 256、Windows 用 PowerShell Get-FileHash。
 * 只拼命令，不读取任何令牌。
 */
export function runtimeArtifactVerifyCommand(target: RuntimePlatform): string {
  const base = `autoai-runtime-${target.os}-${target.arch}`
  const name = target.os === 'windows' ? `${base}.exe` : base
  const dir = '.ws-agents/runtime-artifacts'
  if (target.os === 'windows') {
    return `cd ${dir}; $exp=(Get-Content .\\${name}.json | ConvertFrom-Json).sha256; $got=(Get-FileHash .\\${name} -Algorithm SHA256).Hash.ToLower(); if ($exp -eq $got) { 'SHA256 OK' } else { 'SHA256 MISMATCH' }`
  }
  const tool = target.os === 'darwin' ? 'shasum -a 256' : 'sha256sum'
  return `cd ${dir} && exp=$(sed -n 's/.*"sha256" *: *"\\([0-9a-f]*\\)".*/\\1/p' ${name}.json) && got=$(${tool} ${name} | awk '{print $1}') && [ "$exp" = "$got" ] && echo 'SHA256 OK'`
}

/**
 * 一次复制即可完成「下载制品 + 下载清单 + SHA256 校验」的命令。
 * 目标机在网关仓库根目录执行；期望值取自同名 `.json`，不读取任何令牌。
 */
export function runtimeArtifactInstallCommand(target: RuntimePlatform): string {
  const base = `autoai-runtime-${target.os}-${target.arch}`
  const name = target.os === 'windows' ? `${base}.exe` : base
  const dir = '.ws-agents/runtime-artifacts'
  const url = `https://github.com/songzhang-coder/autobot/releases/latest/download/${name}`
  if (target.os === 'windows') {
    return `New-Item -ItemType Directory -Force ${dir} | Out-Null; Invoke-WebRequest -Uri ${url} -OutFile ${dir}/${name}; Invoke-WebRequest -Uri ${url}.json -OutFile ${dir}/${name}.json; $exp=(Get-Content ${dir}/${name}.json | ConvertFrom-Json).sha256; $got=(Get-FileHash ${dir}/${name} -Algorithm SHA256).Hash.ToLower(); if ($exp -eq $got) { 'SHA256 OK' } else { 'SHA256 MISMATCH' }`
  }
  const tool = target.os === 'darwin' ? 'shasum -a 256' : 'sha256sum'
  return `mkdir -p ${dir} && curl -fsSL ${url} -o ${dir}/${name} && curl -fsSL ${url}.json -o ${dir}/${name}.json && (cd ${dir} && exp=$(sed -n 's/.*"sha256" *: *"\\([0-9a-f]*\\)".*/\\1/p' ${name}.json) && got=$(${tool} ${name} | awk '{print $1}') && [ "$exp" = "$got" ] && echo 'SHA256 OK')`
}

/** 制品缺失时的可执行指引（不包含任何设备令牌）。 */
export function runtimeArtifactGuidance(target: RuntimePlatform): string {
  const base = `autoai-runtime-${target.os}-${target.arch}`
  const name = target.os === 'windows' ? `${base}.exe` : base
  const url = `https://github.com/songzhang-coder/autobot/releases/latest/download/${name}`
  const dir = '.ws-agents/runtime-artifacts'
  return `网关缺少 ${target.os}/${target.arch} 的 runtime 制品（${name}）。请先在网关仓库执行 \`bun run build:runtime\`，或直接复制下面整段命令（下载并校验 SHA256，期望值取自同名 .json）：${runtimeArtifactInstallCommand(target)}；也可手动从 GitHub Release 下载 ${url}（及 ${name}.json）放入 \`${dir}/\`，然后重试「添加本机」。`
}

/**
 * runtime 制品版本与网关版本不一致时的提示（空串表示无需提示）。
 * 升级网关后旧 runtime 制品仍会被新会话使用，行为漂移很难自查，因此就绪文案要显式提示重新部署。
 */
export function runtimeArtifactVersionNotice(status: RuntimeArtifactStatus | null): string {
  const artifact = String(status?.version || '').trim()
  const gateway = String(status?.gatewayVersion || '').trim()
  if (!artifact || !gateway || artifact === gateway) return ''
  return `注意：runtime 制品版本 ${artifact} 与网关版本 ${gateway} 不一致，升级后请重新部署该平台的 runtime 制品（bun run build:runtime，或从 GitHub Release 下载并校验 SHA256），否则新会话仍会跑旧 runtime。`
}

export type RuntimeArtifactReadiness = {
  state: 'checking' | 'ready' | 'missing' | 'error'
  text: string
}

/**
 * 「添加本机」弹窗的只读就绪文案：
 * - checking：请求尚未返回；
 * - ready：制品可用，显示版本（无 semver 时说明已就绪）；
 * - missing：显示可执行指引，避免复制命令后才发现 404。
 */
export function runtimeArtifactReadinessText(
  status: RuntimeArtifactStatus | null,
  target: RuntimePlatform,
): RuntimeArtifactReadiness {
  if (!status) {
    return { state: 'checking', text: `正在检查 ${target.os}/${target.arch} 的 runtime 制品…` }
  }
  if (status.available) {
    const name = status.detail || `autoai-runtime-${target.os}-${target.arch}`
    const version = status.version ? `v${status.version}` : '版本未知'
    const note = runtimeArtifactVersionNotice(status)
    const text = `runtime 制品已就绪（${name}，${version}），复制命令后可在目标机安装。`
    return { state: 'ready', text: note ? `${text}${note}` : text }
  }
    if (status.error) {
    const code = status.error.trim()
    if (code === 'HTTP 401' || code === 'HTTP 403') {
      return {
        state: 'error',
        text: `登录状态已失效或无权限（${status.error}）：请重新登录后再添加工作环境；若仍是 403，请让管理员确认当前账号的工作环境权限。`,
      }
    }
    if (code === 'HTTP 404') {
      return {
        state: 'error',
        text: `当前网关不支持 runtime 制品状态查询（${status.error}，可能版本过旧）：请升级网关后重试；临时也可先在网关主机运行 bun run build:runtime（或从 GitHub Release 放置 autoai-runtime-${target.os}-${target.arch} 与同名 .json），再复制安装命令。`,
      }
    }
    const offline = /failed to fetch|load failed|networkerror|fetch failed|network request failed|network down/i.test(status.error)
    const text = offline
      ? `无法连接网关：请确认网关进程在运行、网络可达，然后重试查询 ${target.os}/${target.arch} 的 runtime 制品状态（${status.error}）。`
      : `无法确认 ${target.os}/${target.arch} 的 runtime 制品状态（${status.error}）：请先确认已登录且网关可访问后重试；若稍后仍提示缺失，再按指引补齐制品。`
    return { state: 'error', text }
  }
  return { state: 'missing', text: runtimeArtifactGuidance(target) }
}
