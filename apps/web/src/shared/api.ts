/**
 * HTTP API 客户端：统一处理 Cookie 凭证、REST {ok,data} 信封解包，以及 401 跳转登录。
 * 行为对齐 shared/wsAuth 的 API 解析约定。
 */

import { redirectToLogin } from './loginRedirect'

declare global {
  interface Window {
    __wsAuthFetchPatched?: boolean
    __AUTOAI_API_ORIGIN__?: string
  }
}

/** 解析 HTTP API 根地址：注入的 `__AUTOAI_API_ORIGIN__`、query `apiBase`，否则当前页 origin。 */
export function httpOriginForApi(): string {
  const injected = window.__AUTOAI_API_ORIGIN__
  if (injected && String(injected).trim()) {
    return String(injected).trim().replace(/\/+$/, '')
  }
  try {
    const fromQuery = new URLSearchParams(window.location.search).get('apiBase')
    if (fromQuery && String(fromQuery).trim()) {
      return String(fromQuery).trim().replace(/\/+$/, '')
    }
  } catch {
    /* 无 query 时走当前页 origin */
  }
  return window.location.origin.replace(/\/+$/, '')
}

/** 把指向当前页的 /api 请求改写到 API 源（同源或注入的 `__AUTOAI_API_ORIGIN__`）。 */
function rewriteApiFetchInput(input: RequestInfo | URL): {
  input: RequestInfo | URL
  url: string
} {
  const raw =
    typeof input === 'string'
      ? input
      : input instanceof URL
        ? input.href
        : input.url
  const origin = httpOriginForApi()
  try {
    const u = new URL(raw, window.location.href)
    if (!u.pathname.startsWith('/api/') || u.origin === origin) {
      return { input, url: u.toString() }
    }
    const rewritten = origin + u.pathname + u.search + u.hash
    if (typeof input === 'string' || input instanceof URL) {
      return { input: rewritten, url: rewritten }
    }
    return { input: new Request(rewritten, input), url: rewritten }
  } catch {
    return { input, url: raw }
  }
}

/** 将相对 API 路径拼成绝对 URL。 */
export function apiUrl(path: string): string {
  return new URL(path, httpOriginForApi() + '/').toString()
}

/** 判断目标 URL 是否属于本站 /api/*。 */
function isApiUrl(url: string): boolean {
  try {
    const u = new URL(url, httpOriginForApi() + '/')
    return u.pathname.startsWith('/api/')
  } catch {
    return false
  }
}

/**
 * 给 fetch 打补丁：对 /api/* 强制 credentials:include；
 * 非公开页收到 401（含登录过期）时进入登录：
 * Host 已挂载则走 autoaiNeedLogin（网页跳 /login，桌面进页内登录），否则直接跳 /login。
 * 首页 `/` 保持可浏览，不因匿名接口 401 被带走。
 */
export function installFetchCredentials(): void {
  if (window.__wsAuthFetchPatched) return
  window.__wsAuthFetchPatched = true
  const orig = window.fetch.bind(window)
  window.fetch = (async function (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> {
    const rewritten = rewriteApiFetchInput(input)
    const url = rewritten.url
    const nextInit: RequestInit = init ? { ...init } : {}
    if (isApiUrl(url)) {
      nextInit.credentials = 'include'
    }
    const res = await orig(rewritten.input, nextInit)
    if (
      res.status === 401 &&
      isApiUrl(url) &&
      !url.includes('/api/auth/login') &&
      !url.includes('/api/auth/sso/') &&
      !url.includes('/api/auth/google/') &&
      !url.includes('/api/auth/providers') &&
      !url.includes('/api/auth/me') &&
      !url.includes('/api/plugins/store')
    ) {
      const path = window.location.pathname
      const publicPage =
        path === '/' ||
        path === '/login' ||
        path.endsWith('/login.html')
      if (!publicPage) {
        const needLogin = window.autoaiNeedLogin
        if (typeof needLogin === 'function') {
          needLogin(true)
        } else {
          redirectToLogin()
        }
      }
    }
    return res
  }) as typeof fetch
}

type ApiEnvelope = {
  ok?: boolean
  error?: boolean
  message?: string
  data?: unknown
  total?: number
  page?: number
  pageSize?: number
}

/**
 * 网关/鉴权层直接返回的英文错误码 → 可操作的中文文案。
 * 仅映射已知的裸错误码；服务端已给出可读 message 时原样保留。
 */
const API_ERROR_HINTS: Record<string, string> = {
  unauthenticated: '登录已过期或未登录，请重新登录后重试。',
  unauthorized: '登录已过期或未登录，请重新登录后重试。',
  forbidden: '当前账号没有权限执行该操作，请确认登录账号或联系管理员。',
  'session not found': '会话不存在，或不属于当前登录账号；请刷新页面后重试。',
  'not found': '接口或资源不存在（HTTP 404）：请刷新页面后重试；若仍失败请确认网关版本与页面版本一致。',
  'method not allowed': '接口不支持该请求方法，请刷新页面或确认网关版本与页面一致。',
  // 工作环境（/api/runtime/devices*）的管理服务或存储未就绪时，后端会直接回英文原文。
  'runtime manager is required':
    '工作环境服务尚未就绪：请确认网关已正常启动并能连接数据库后重试；若持续失败请查看网关日志。',
  'user device store unavailable':
    '工作环境存储不可用：请确认网关已正常启动并能连接数据库后重试；若持续失败请查看网关日志。',
  'sshuser is required': '添加 SSH 主机时缺少登录用户名：请填写 SSH 用户名（如 zhangsan）后重试。',
  'deviceid is required': '缺少设备 ID：请刷新「工作环境」列表后重试。',
  'runtime token required': '缺少本机 runtime 令牌，请回到「添加本机」重新生成安装命令。',
  'invalid runtime token': '本机 runtime 令牌无效或已过期，请回到「添加本机」重新生成安装命令。',
  // 会话已建但还没连到执行端：README/FAQ 里叫「添加本机」，这里直接指过去。
  'session is not attached':
    '会话还没连上执行端（本机 runtime）。请打开「添加本机」确认设备在线，再用该设备新建助手或会话后重试。',
  // 目标设备不在线 / 没有可用执行端。
  'linux host unavailable':
    '工作环境不可用：没有在线的本机执行端。请打开「添加本机」确认设备在线（离线时重新执行安装命令），然后重试。',
  // 插件动作需要插件运行时；未安装/未启用时用户只看到英文原文。
  'plugin action runtime is not configured':
    '插件动作未启用：请先安装对应插件并在插件设置里启用，或刷新页面后重试。',
  'invalid token': '登录令牌无效或已过期，请重新登录后重试。',
  // 上传接口在请求体超限时直接回英文原文；附件上传是宿主面板高频操作。
  'http: request body too large': '上传内容过大，请压缩文件、减少附件数量后重试。',
  'request body too large': '上传内容过大，请压缩文件、减少附件数量后重试。',
}

/** 把失败响应整理成用户能看懂、知道下一步怎么做的错误文案。 */
export function apiErrorMessage(
  res: Pick<Response, 'status' | 'statusText'>,
  body: ApiEnvelope | null | undefined,
): string {
  const raw = typeof body?.message === 'string' ? body.message.trim() : ''
  const hint = raw ? API_ERROR_HINTS[raw.toLowerCase()] : ''
  if (raw && hint) return hint
  if (raw && !/^http \d{3}$/i.test(raw)) return raw
  const status = res.status
  if (status === 401) return '登录已过期或未登录，请重新登录后重试。'
  if (status === 403) return '当前账号没有权限执行该操作，请确认登录账号或联系管理员。'
  if (status === 404) return '接口或资源不存在（HTTP 404），请确认网关版本与页面版本一致。'
  if (status === 413) return '上传内容过大（HTTP 413），请压缩文件、减少附件数量后重试。'
  if (status === 429) return '请求过于频繁（HTTP 429），请稍候再试。'
  if (status === 502 || status === 503 || status === 504) {
    return `网关暂时不可用（HTTP ${status}），可能正在重启或后端尚未就绪，请稍候重试。`
  }
  if (status >= 500) return `网关内部错误（HTTP ${status}），请稍后重试或查看网关日志。`
  // 不拼接 res.statusText：浏览器给的 `Bad Request`/`Internal Server Error` 是英文原文，
  // 对用户没有下一步指引，还可能把网关返回的英文错误直接暴露出来。
  return `请求失败（HTTP ${status}），请确认输入内容后重试；若反复出现请刷新页面或查看网关日志。`
}

/** 统一把 catch 到的异常转成用户可读文案（网络不可达时给出排查方向）。 */
export function userFacingError(err: unknown): string {
  if (err instanceof Error) {
    const msg = err.message.trim()
    if (/failed to fetch|load failed|networkerror|fetch failed|network request failed/i.test(msg)) {
      return '无法连接网关：请确认网关进程在运行、网络可达，然后重试。'
    }
    if (msg) return msg
  }
  const text = String(err ?? '').trim()
  return text || '操作失败，请稍后重试。'
}

/**
 * 读取失败响应并整理成可操作中文：优先用响应信封里的 message（走 apiErrorMessage 映射），
 * 否则按 HTTP 状态给中文提示，避免把 `Internal Server Error`、HTML 错误页或 statusText 原文抛给用户。
 */
export async function responseErrorText(
  res: Pick<Response, 'status' | 'statusText'> & { text: () => Promise<string> },
): Promise<string> {
  const text = await res.text().catch(() => '')
  let body: ApiEnvelope | null = null
  if (text.trim().startsWith('{')) {
    try {
      body = JSON.parse(text) as ApiEnvelope
    } catch {
      body = null
    }
  }
  return apiErrorMessage(res, body)
}

/** 解析 REST 信封：error:true 或非 2xx 时抛错，否则返回原始 JSON body。 */
export async function parseApiEnvelope(res: Response): Promise<ApiEnvelope> {
  const body = (await res.json().catch(() => ({}))) as ApiEnvelope
  if (body && body.error === true) {
    throw new Error(apiErrorMessage(res, body))
  }
  if (!res.ok) {
    throw new Error(apiErrorMessage(res, body))
  }
  return body
}

/** 取出信封中的 data 字段；无 data 时返回整个 body。 */
export async function parseApiResponse<T = unknown>(res: Response): Promise<T> {
  const body = await parseApiEnvelope(res)
  return (body.data !== undefined ? body.data : body) as T
}

/** 解析列表类响应，附带分页字段。 */
export async function parseApiList<T = unknown>(
  res: Response,
): Promise<{ items: T[]; total?: number; page?: number; pageSize?: number }> {
  const body = await parseApiEnvelope(res)
  return {
    items: Array.isArray(body.data) ? (body.data as T[]) : [],
    total: body.total,
    page: body.page,
    pageSize: body.pageSize,
  }
}
