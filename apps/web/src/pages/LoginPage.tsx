/**
 * 登录页：与 autoai 宿主共用 HostLoginPage。
 * 带 device 时为桌面端授权；已登录则交给 /desktop/verify 写出统一完成页，不在本页再 approve。
 */
import { useEffect, useState } from 'react'
import { apiUrl } from '@/shared/api'
import {
  authStartUrl,
  fetchAuthMe,
  fetchAuthProvidersLoad,
  openDesktopApp,
  redirectAfterLogin,
  type AuthProviderId,
} from '@/shared/auth'
import { PRODUCT_NAME } from '@/shared/productName'
import { HostLoginPage } from '@/features/plugin-host/widgets/HostLoginPage'

function readQuery(name: string): string {
  try {
    return new URLSearchParams(window.location.search).get(name) || ''
  } catch {
    return ''
  }
}

export function LoginPage() {
  const [error] = useState(readQuery('error'))
  const deviceId = readQuery('device')
  const returned = readQuery('authorized') === '1'
  const fromVerify = readQuery('via') === 'verify'
  const [checking, setChecking] = useState(!returned)
  const desktopDone = returned
  const [googleEnabled, setGoogleEnabled] = useState(false)
  const [providersFailure, setProvidersFailure] = useState('')

  useEffect(() => {
    document.title = desktopDone
      ? `已授权 ${PRODUCT_NAME}`
      : deviceId
        ? `授权 ${PRODUCT_NAME}`
        : `登录 ${PRODUCT_NAME}`
  }, [deviceId, desktopDone])

  useEffect(() => {
    let cancelled = false
    if (returned) {
      openDesktopApp()
      return
    }
    ;(async () => {
      const [user, providersLoad] = await Promise.all([
        fetchAuthMe(),
        fetchAuthProvidersLoad(),
      ])
      if (cancelled) return
      setGoogleEnabled(providersLoad.providers.includes('google'))
      setProvidersFailure(providersLoad.failure)
      if (user && deviceId) {
        if (fromVerify) {
          await redirectAfterLogin()
          return
        }
        window.location.replace(
          apiUrl(
            `/api/auth/desktop/verify?device=${encodeURIComponent(deviceId)}`,
          ),
        )
        return
      }
      if (user) {
        await redirectAfterLogin()
        return
      }
      setChecking(false)
    })()
    return () => {
      cancelled = true
    }
  }, [deviceId, returned, fromVerify])

  function startProvider(id: AuthProviderId) {
    window.location.assign(authStartUrl(id, { deviceId }))
  }

  if (desktopDone) {
    return (
      <HostLoginPage
        authorized
        title={`已授权 ${PRODUCT_NAME}`}
      />
    )
  }

  return (
    <HostLoginPage
      checking={checking}
      error={error}
      googleEnabled={googleEnabled}
      providersFailure={providersFailure}
      title={
        deviceId
          ? checking
            ? `正在授权 ${PRODUCT_NAME}`
            : `授权 ${PRODUCT_NAME}`
          : undefined
      }
      description={
        deviceId
          ? checking
            ? `正在确认登录态并返回 ${PRODUCT_NAME} 桌面端`
            : `选择账号登录，授权后返回 ${PRODUCT_NAME} 桌面端即可发任务`
          : undefined
      }
      onProvider={startProvider}
    />
  )
}
