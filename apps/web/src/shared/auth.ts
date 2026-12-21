/**
 * 鉴权与导航：登录态查询、登录/登出、登录成功后进入工作台。
 * React SPA 工作页路径为 /。
 */

import { apiUrl, parseApiResponse } from './api'
import { readLoginRedirectParam, redirectToLogin } from './loginRedirect'
import { clearCurrentAuthUser, setCloudDesktopEnabled, setCurrentAuthUser, setLocalLoginEnabled } from './authRuntime'
import type { AuthUser } from './types'

export type AuthMeInfo = { user: AuthUser | null; localLogin: boolean; cloudDesktopEnabled: boolean }

/** 查询当前 Cookie 会话与是否开启本机免登模式（WS_LOCAL_LOGIN=1）；未登录返回 null。 */
export async function fetchAuthMeInfo(): Promise<AuthMeInfo> {
  const r = await fetch(apiUrl('/api/auth/me'))
  if (r.status === 401) return { user: null, localLogin: false, cloudDesktopEnabled: true }
  const data = await parseApiResponse<{
    user?: AuthUser
    localLogin?: boolean
    cloudDesktopEnabled?: boolean
  }>(r)
  return {
    user: data && data.user ? data.user : null,
    localLogin: !!data?.localLogin,
    cloudDesktopEnabled: data?.cloudDesktopEnabled !== false,
  }
}

/** 查询当前 Cookie 会话对应用户；未登录返回 null。 */
export async function fetchAuthMe(): Promise<AuthUser | null> {
  return (await fetchAuthMeInfo()).user
}

/** 用 /api/auth/me 写入或清空当前身份，并同步本机免登模式开关。 */
export async function hydrateAuthUser(): Promise<AuthUser | null> {
  const info = await fetchAuthMeInfo()
  if (info.user) {
    setLocalLoginEnabled(info.localLogin)
    setCloudDesktopEnabled(info.cloudDesktopEnabled)
    setCurrentAuthUser(info.user)
    return info.user
  }
  clearCurrentAuthUser()
  return null
}

export type AuthProviderId = 'sso' | 'google' | 'local'

/** 已配置的登录方式（加载失败按空处理；需要失败原因时用下面的 fetchAuthProvidersLoad）。 */
export async function fetchAuthProviders(): Promise<AuthProviderId[]> {
  return (await fetchAuthProvidersLoad()).providers
}

export type AuthProvidersLoad = { providers: AuthProviderId[]; failure: string }

/**
 * 加载登录方式并带回失败原因。
 * 登录页需要区分「确实没配置」与「请求失败」，否则会把网关故障误报成配置问题。
 */
export async function fetchAuthProvidersLoad(): Promise<AuthProvidersLoad> {
  try {
    const r = await fetch(apiUrl('/api/auth/providers'))
    const data = await parseApiResponse<{ providers?: Array<{ id?: string }> }>(r)
    const list = Array.isArray(data?.providers) ? data.providers : []
    const out: AuthProviderId[] = []
    for (const item of list) {
      if (item?.id === 'sso' || item?.id === 'google' || item?.id === 'local') out.push(item.id)
    }
    return { providers: out, failure: '' }
  } catch (error) {
    const message = String((error as Error)?.message ?? error ?? '').trim()
    return { providers: [], failure: message || '登录方式接口请求失败' }
  }
}

/** 构造企业 SSO / Google 浏览器登录入口（保留 redirect 与桌面 device）。 */
export function authStartUrl(
  provider: AuthProviderId,
  opts?: { deviceId?: string },
): string {
  const path =
    provider === 'google' ? '/api/auth/google/start' : '/api/auth/sso/start'
  const u = new URL(apiUrl(path))
  const redirect = readLoginRedirectParam()
  if (redirect) u.searchParams.set('redirect', redirect)
  const device = String(opts?.deviceId || '').trim()
  if (device) u.searchParams.set('device', device)
  return u.toString()
}

/** 桌面端自定义协议，浏览器授权完成后唤回 App。 */
export const DESKTOP_APP_RETURN_URL = 'autoai://auth/complete'

/** 用自定义协议把桌面端拉到前台。只走 iframe，不顶层跳转，避免 Windows 把当前页冲掉。 */
export function openDesktopApp(): void {
  try {
    const frame = document.createElement('iframe')
    frame.setAttribute('aria-hidden', 'true')
    frame.style.display = 'none'
    frame.src = DESKTOP_APP_RETURN_URL
    document.body.appendChild(frame)
    window.setTimeout(() => {
      try {
        frame.remove()
      } catch {
        /* ignore */
      }
    }, 2500)
  } catch {
    /* ignore */
  }
}

/** 登出并跳到登录页（不保留回跳）。 */
export async function logout(): Promise<void> {
  await fetch(apiUrl('/api/auth/logout'), { method: 'POST' })
  clearCurrentAuthUser()
  redirectToLogin({ returnPath: null })
}

/**
 * 构建工作页 URL（/）。
 * 不写 agent：当前 Agent 由打开任务/创建弹窗写入内存态。
 */
export function buildWorkbenchUrl(): string {
  const u = new URL('/', window.location.origin)
  return u.pathname + u.search
}

/**
 * 登录成功（或登录页检测到已登录）后的导航：
 * 有合法 redirect 则回跳来源页，否则进入工作台。
 */
export async function redirectAfterLogin(): Promise<void> {
  const next = readLoginRedirectParam()
  if (next) {
    window.location.replace(next)
    return
  }
  window.location.replace(buildWorkbenchUrl())
}
