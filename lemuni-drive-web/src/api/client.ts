// 统一的接口调用（docs/spec.md §15）：
// - 前缀 /api/v1，JSON；
// - 非 GET 请求自动带 X-Lemuni-CSRF（会话 CSRF 令牌，§12.2）；
// - 错误统一成 ApiError（{"error": {"code", "message", "detail"}}）；
// - 「管理远程服务器」时把请求转发到 /api/v1/remotes/{id}/proxy/...（§11），由 setTarget 切换。
let csrf = ''
let target: number | null = null

export function setCsrf(t: string | undefined | null) {
  if (t) csrf = t
}
export function clearCsrf() {
  csrf = ''
}
export function getCsrf() {
  return csrf
}

/** 切换管理目标：null 为本机（当前服务），数字为远程服务器 ID。 */
export function setTarget(remoteId: number | null) {
  target = remoteId
}
export function getTarget() {
  return target
}

export const BASE = '/api/v1'

/** 组装接口地址。local=true 时忽略远程管理目标（例如远程服务器列表本身、事件流）。 */
export function apiURL(path: string, query?: Record<string, unknown>, local = false): string {
  let url: string
  if (path.startsWith('/api/')) url = path
  else if (!local && target != null) url = `${BASE}/remotes/${target}/proxy${path}`
  else url = BASE + path
  const qs = buildQuery(query)
  return qs ? url + (url.includes('?') ? '&' : '?') + qs : url
}

export function buildQuery(query?: Record<string, unknown>): string {
  if (!query) return ''
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    if (Array.isArray(v)) v.forEach((x) => p.append(k, String(x)))
    else p.append(k, String(v))
  }
  return p.toString()
}

export class ApiError extends Error {
  code: string
  status: number
  detail?: Record<string, any>
  constructor(status: number, code: string, message: string, detail?: Record<string, any>) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.detail = detail
  }
}

type Listener = (e: ApiError) => void
const authListeners: Listener[] = []
/** 会话失效、需要绑定两步验证等全局错误的监听（路由据此跳登录页）。 */
export function onAuthError(fn: Listener) {
  authListeners.push(fn)
}

/** 触发全局监听的错误码。reauth_required 由 withReauth 在调用处处理，不在这里。 */
export const GLOBAL_AUTH_CODES = ['unauthorized', 'totp_required', 'totp_setup_required', 'setup_required']

export interface RequestOptions {
  signal?: AbortSignal
  headers?: Record<string, string>
  query?: Record<string, unknown>
  /** 返回原始 Response（下载文本预览等）。 */
  raw?: boolean
  /** 原样作为请求体（Blob / ArrayBuffer / 字符串），不做 JSON 编码。 */
  body?: BodyInit
  local?: boolean
}

function needsCsrf(method: string) {
  return method !== 'GET' && method !== 'HEAD'
}

/** 解析错误响应；兼容非 JSON 的网关错误页。 */
export async function toApiError(res: Response): Promise<ApiError> {
  let data: any = null
  try {
    const text = await res.text()
    if (text) data = JSON.parse(text)
  } catch {
    data = null
  }
  const err = data?.error || {}
  return new ApiError(res.status, err.code || 'http_' + res.status, err.message || `请求失败（${res.status}）`, err.detail)
}

export function emitAuthError(e: ApiError) {
  if (GLOBAL_AUTH_CODES.includes(e.code)) authListeners.forEach((fn) => fn(e))
}

export async function request<T = any>(method: string, path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
  const url = apiURL(path, opts.query, opts.local)
  const headers: Record<string, string> = { Accept: 'application/json', ...(opts.headers || {}) }
  let payload: BodyInit | undefined
  if (opts.body !== undefined) {
    payload = opts.body
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    payload = JSON.stringify(body)
  }
  if (needsCsrf(method) && csrf) headers['X-Lemuni-CSRF'] = csrf
  let res: Response
  try {
    res = await fetch(url, { method, headers, body: payload, credentials: 'same-origin', signal: opts.signal, redirect: 'error' })
  } catch (e: any) {
    if (e?.name === 'AbortError') throw e
    throw new ApiError(0, 'network', '无法连接服务器，请检查网络')
  }
  // 服务端可能在响应头里轮换 CSRF 令牌
  const rotated = res.headers.get('X-Lemuni-CSRF')
  if (rotated) setCsrf(rotated)
  if (!res.ok) {
    const e = await toApiError(res)
    emitAuthError(e)
    throw e
  }
  if (opts.raw) return res as any
  if (res.status === 204) return undefined as T
  const text = await res.text()
  if (!text) return undefined as T
  let data: any
  try {
    data = JSON.parse(text)
  } catch {
    throw new ApiError(res.status, 'bad_response', '服务器返回了无法识别的内容')
  }
  if (data && typeof data === 'object' && typeof data.csrf === 'string') setCsrf(data.csrf)
  return data as T
}

export const api = {
  get: <T = any>(p: string, query?: Record<string, unknown>, o: RequestOptions = {}) => request<T>('GET', p, undefined, { ...o, query }),
  post: <T = any>(p: string, b?: unknown, o?: RequestOptions) => request<T>('POST', p, b ?? {}, o),
  put: <T = any>(p: string, b?: unknown, o?: RequestOptions) => request<T>('PUT', p, b ?? {}, o),
  patch: <T = any>(p: string, b?: unknown, o?: RequestOptions) => request<T>('PATCH', p, b ?? {}, o),
  del: <T = any>(p: string, b?: unknown, o?: RequestOptions) => request<T>('DELETE', p, b, o),
}

/** 列表接口统一取 items：兼容直接返回数组。 */
export function itemsOf<T>(r: any): T[] {
  if (Array.isArray(r)) return r as T[]
  if (r && Array.isArray(r.items)) return r.items as T[]
  return []
}

/**
 * 用 XMLHttpRequest 发送二进制请求体，以便拿到上传进度（fetch 拿不到）。
 * 自动带 CSRF；返回解析后的 JSON。
 */
export function xhrSend<T = any>(
  method: string,
  url: string,
  body: Blob,
  opts: { onProgress?: (loaded: number) => void; signal?: AbortSignal; headers?: Record<string, string> } = {},
): Promise<T> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open(method, url, true)
    xhr.withCredentials = true
    xhr.setRequestHeader('Accept', 'application/json')
    xhr.setRequestHeader('Content-Type', 'application/octet-stream')
    if (csrf) xhr.setRequestHeader('X-Lemuni-CSRF', csrf)
    for (const [k, v] of Object.entries(opts.headers || {})) xhr.setRequestHeader(k, v)
    if (opts.onProgress) xhr.upload.onprogress = (e) => opts.onProgress!(e.loaded)
    const onAbort = () => xhr.abort()
    opts.signal?.addEventListener('abort', onAbort)
    xhr.onload = () => {
      opts.signal?.removeEventListener('abort', onAbort)
      let data: any = null
      try {
        data = xhr.responseText ? JSON.parse(xhr.responseText) : null
      } catch {
        data = null
      }
      if (xhr.status >= 200 && xhr.status < 300) return resolve(data as T)
      const err = data?.error || {}
      const e = new ApiError(xhr.status, err.code || 'http_' + xhr.status, err.message || `请求失败（${xhr.status}）`, err.detail)
      emitAuthError(e)
      reject(e)
    }
    xhr.onerror = () => {
      opts.signal?.removeEventListener('abort', onAbort)
      reject(new ApiError(0, 'network', '无法连接服务器，请检查网络'))
    }
    xhr.onabort = () => {
      opts.signal?.removeEventListener('abort', onAbort)
      reject(new DOMException('已取消', 'AbortError'))
    }
    xhr.send(body)
  })
}

/** 触发浏览器原生下载。 */
export function downloadURL(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.rel = 'noopener noreferrer'
  document.body.appendChild(a)
  a.click()
  a.remove()
}
