import type { AuthUser } from './types'

let currentUser: AuthUser | null = null
/** 本机免登模式（WS_LOCAL_LOGIN=1）运行态；来自 /api/auth/me 的 localLogin 布尔。 */
let localLoginEnabled = false
/** 平台云桌面能力位（WS_CLOUD_DESKTOP=0 时关闭）；来自 /api/auth/me 的 cloudDesktopEnabled。 */
let cloudDesktopEnabled = true
const listeners = new Set<() => void>()

function emit(): void {
  for (const listener of listeners) listener()
}

/** 写入当前已认证用户，工作区所有用户分区请求统一读取该身份。 */
export function setCurrentAuthUser(user: AuthUser): void {
  currentUser = user
  emit()
}

/** 清掉当前身份，随后由登录守卫进入登录页。 */
export function clearCurrentAuthUser(): void {
  currentUser = null
  localLoginEnabled = false
  cloudDesktopEnabled = true
  emit()
}

/** 设置本机免登模式开关（仅布尔状态，不包含任何配置）。 */
export function setLocalLoginEnabled(enabled: boolean): void {
  if (localLoginEnabled === enabled) return
  localLoginEnabled = enabled
  emit()
}

/** 读取本机免登模式开关，供工作台顶部黄色提示条使用。 */
export function getLocalLoginEnabled(): boolean {
  return localLoginEnabled
}

/** 设置平台云桌面能力位（仅布尔，不含其它配置）。 */
export function setCloudDesktopEnabled(enabled: boolean): void {
  if (cloudDesktopEnabled === enabled) return
  cloudDesktopEnabled = enabled
  emit()
}

/** 读取平台云桌面能力位：false 时前端隐藏「新建 Ubuntu 云桌面」，改用添加本机。 */
export function getCloudDesktopEnabled(): boolean {
  return cloudDesktopEnabled
}

/** 订阅身份变化，供 Host 与工作台共用同一份登录态。 */
export function subscribeCurrentAuthUser(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** 已登录则返回用户，否则返回 null。 */
export function getCurrentAuthUserOrNull(): AuthUser | null {
  return currentUser
}

/** 读取当前已认证用户；登录守卫完成后再读。 */
export function getCurrentAuthUser(): AuthUser {
  if (!currentUser) throw new Error('当前登录用户尚未初始化')
  return currentUser
}

/** 读取后端工作区分区使用的稳定用户主键。 */
export function getCurrentAuthUserId(): string {
  const user = getCurrentAuthUser()
  const id = String(user.id || user.user || user.name || '').trim()
  if (!id) throw new Error('当前登录账号为空，无法解析用户工作区')
  return id
}
