/** 登录页「可用登录方式」提示：把登录方式判断抽成纯函数，便于单测与复用。 */
export type LoginMethodAvailability = {
  sso: boolean
  google: boolean
  local: boolean
}

/**
 * 返回值直接展示在登录按钮旁的说明行：
 * - 有企业 SSO / Google：列出可用账号类型；
 * - 仅本地开发登录：说明 WS_LOCAL_LOGIN=1；
 * - 什么都没有：给出开启登录方式的具体做法，而不是只报「未配置」。
 */
export function loginMethodsHint({ sso, google, local }: LoginMethodAvailability): string {
  const methods = [sso ? '企业 SSO' : null, google ? 'Google' : null].filter(Boolean)
  if (methods.length > 0) {
    return `使用 ${methods.join(' 或 ')} 账号登录`
  }
  if (local) {
    return '已开启本机开发登录（WS_LOCAL_LOGIN=1）'
  }
  return '当前未配置任何登录方式：生产部署请配置企业 SSO 或 GOOGLE_CLIENT_* 后重启网关；本机开发可在网关环境变量设置 WS_LOCAL_LOGIN=1 后重启，再访问本页登录。'
}
