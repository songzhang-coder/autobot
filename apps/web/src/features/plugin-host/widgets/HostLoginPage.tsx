import { useEffect, useState } from 'react'
import { Button } from '@/shared/ui'
import { PRODUCT_NAME } from '@/shared/productName'
import {
  DESKTOP_APP_RETURN_URL,
  fetchAuthProviders,
  openDesktopApp,
  type AuthProviderId,
} from '@/shared/auth'
import { readLoginRedirectParam } from '@/shared/loginRedirect'
import { isNativeHost, postNative } from '../native'
import { DesktopWindowControls } from '@/features/desktop-chrome/DesktopWindowControls'
import { loginMethodsHint } from './loginPageModel'
import { loginErrorText } from './loginErrorText'
import type { HostChatState } from './HostChat'

type HostLoginPageProps = {
  state?: HostChatState
  /** /login 路由：检查登录态中 */
  checking?: boolean
  error?: string
  googleEnabled?: boolean
  ssoEnabled?: boolean
  /** 网页 SSO（含桌面 device 授权）；不传则走 postNative */
  onProvider?: (id: AuthProviderId) => void
  authorized?: boolean
  title?: string
  description?: string
}

/**
 * 客户端与网页共用的登录页。
 * Native：点登录走桌面授权。网页 / 路由：企业 SSO / Google。
 */
export function HostLoginPage({
  state,
  checking = false,
  error = '',
  googleEnabled: googleEnabledProp,
  ssoEnabled: ssoEnabledProp,
  onProvider,
  authorized = false,
  title,
  description,
}: HostLoginPageProps) {
  const restoring = checking || !!state?.restoring
  const offlineHint = String(state?.authMessage || '').trim()
  const nativeHost = isNativeHost() && !onProvider
  const [providers, setProviders] = useState<AuthProviderId[] | null>(null)

  useEffect(() => {
    if (nativeHost || authorized) return
    if (googleEnabledProp != null && ssoEnabledProp != null) return
    let cancelled = false
    void fetchAuthProviders().then((list) => {
      if (!cancelled) setProviders(list)
    })
    return () => {
      cancelled = true
    }
  }, [nativeHost, googleEnabledProp, ssoEnabledProp, authorized])

  const googleEnabled =
    googleEnabledProp ?? (providers?.includes('google') ?? false)
  const ssoEnabled =
    ssoEnabledProp ?? (providers?.includes('sso') ?? false)
  const localEnabled = providers?.includes('local') ?? false
  const heading = title || PRODUCT_NAME
  const shownError = loginErrorText(error || offlineHint)
  const desc =
    description || (authorized ? '可以关闭此页，桌面端会自动进入。' : '')

  function startLogin(provider?: AuthProviderId) {
    if (onProvider && provider) {
      onProvider(provider)
      return
    }
    postNative(provider ? { type: 'login', provider } : { type: 'login' })
  }

    const loginMethods = [
    ssoEnabled ? '企业 SSO' : null,
    googleEnabled ? 'Google' : null,
  ].filter(Boolean)
  const loginHint = loginMethodsHint({
    sso: ssoEnabled,
    google: googleEnabled,
    local: localEnabled,
  })
  const localLoginHref = (() => {
    if (typeof window === 'undefined') return '/api/auth/local/login'
    let redirect = readLoginRedirectParam()
    if (!redirect) {
      // 桌面端 / Flutter 授权页（/login?device=…）：本地登录后回到 verify，
      // 否则只登录了浏览器，客户端会一直停在 pending 直到授权超时。
      const device = (
        new URLSearchParams(window.location.search).get('device') || ''
      ).trim()
      if (device) {
        redirect = `/api/auth/desktop/verify?device=${encodeURIComponent(device)}`
      }
    }
    return redirect
      ? `/api/auth/local/login?redirect=${encodeURIComponent(redirect)}`
      : '/api/auth/local/login'
  })()

  return (
    <div className="host-login-page">
      {isNativeHost() ? (
        <header className="host-login-head" data-window-drag>
          <DesktopWindowControls />
        </header>
      ) : null}
      <div className="host-login-stage" aria-hidden="true">
        <svg className="host-login-snake" viewBox="0 0 1000 400" preserveAspectRatio="none">
          <path pathLength="1902" d="M-320 200H420L500 96L580 200H1480" />
        </svg>
      </div>
      <div className="host-login-panel">
        <h1 className="host-login-title">{heading}</h1>
        {desc ? <p className="host-login-desc">{desc}</p> : null}
        {shownError ? (
          <div className="host-login-error" role="alert">
            {shownError}
          </div>
        ) : null}
        {authorized ? (
          <div className="host-login-actions">
            <a
              className="host-login-primary"
              href={DESKTOP_APP_RETURN_URL}
              onClick={() => openDesktopApp()}
            >
              打开 autobot
            </a>
            <p className="host-login-hint">若窗口未到前台，可再点打开</p>
          </div>
        ) : restoring && !nativeHost ? null : (
          <div className="host-login-actions">
            {nativeHost ? (
              <Button
                variant="ink"
                className="host-login-primary"
                onClick={() => startLogin()}
              >
                登录
              </Button>
            ) : ssoEnabled ? (
              <Button
                variant="ink"
                className="host-login-primary"
                onClick={() => startLogin('sso')}
              >
                企业 SSO 登录
              </Button>
            ) : null}
            {!nativeHost && localEnabled ? (
              <a
                className={
                  ssoEnabled || googleEnabled
                    ? 'host-login-secondary'
                    : 'host-login-primary'
                }
                href={localLoginHref}
              >
                本地登录（仅本机开发）
              </a>
            ) : null}
            {!nativeHost && googleEnabled ? (
              <Button
                variant={ssoEnabled ? 'default' : 'ink'}
                className={
                  ssoEnabled ? 'host-login-secondary' : 'host-login-primary'
                }
                onClick={() => startLogin('google')}
              >
                Google 账号登录
              </Button>
            ) : null}
          </div>
        )}
        {authorized ? null : restoring ? (
          <p className="host-login-hint">
            {nativeHost ? '正在检查登录态，也可再点登录' : '正在检查登录态…'}
          </p>
        ) : nativeHost ? (
          <p className="host-login-hint">
            {state?.browserLogin
              ? '已在浏览器打开登录页，授权成功后会自动回来'
              : loginMethods.length > 0
                ? `将打开浏览器，使用 ${loginMethods.join(' 或 ')} 账号登录`
                : '将打开浏览器完成登录'}
          </p>
        ) : loginMethods.length === 0 || localEnabled ? (
          <p className="host-login-hint">{loginHint}</p>
        ) : null}
      </div>
    </div>
  )
}
