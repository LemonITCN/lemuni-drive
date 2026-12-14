// 每个接口一个函数（docs/spec.md §15.1）。页面只调用这里，不直接拼地址。
import { api, apiURL, itemsOf, request } from './client'
import type {
  AuditEntry, AuthStep, Conflict, DeleteInfo, DriverInfo, Entry, Info, Job, JobRun, Link, LoginResult, LoginStart, McpToken, Mount, OAuthInfo, OAuthRequest,
  OpResult, Page, PathGrant, PlayInfo, PublicLinkExport, PublicLinkExportInput, PublicLinkInfo, PublicLinkInput, PublicLinkResult, Quota, Remote, ServerStatus,
  SessionInfo, Settings, Share, ShareInspect, ShareInspectQuery, ShareLinkRef, ShareList, ShareSaveInput,
  StorageInfo, StorageInput, Task,
  TaskSpec, TokenCreated, TokenScope, TotpSetup, TrashItem, UpdateInfo, User,
} from './types'
import { normalizeGrant, normalizeScope } from '@/lib/perms'

// 兼容内核 store 里的字段名（store.MCPToken：token_hint / expires / last_used_ip，零值时间省略；
// store.Session：ua；store.User：last_login_at），统一成界面使用的类型。
function zeroTime(t: unknown): string | null {
  if (typeof t !== 'string' || !t || t.startsWith('0001-')) return null
  return t
}
export function normalizeToken(t: any): McpToken {
  return {
    ...t,
    prefix: t.prefix ?? t.token_hint,
    expires_at: zeroTime(t.expires_at ?? t.expires),
    last_used: zeroTime(t.last_used),
    last_ip: t.last_ip ?? t.last_used_ip,
    scope: normalizeScope(t.scope),
  }
}
export function normalizeUser(u: any): User {
  return { ...u, last_login: zeroTime(u.last_login ?? u.last_login_at), locked_until: zeroTime(u.locked_until) }
}
function normalizeSession(x: any): SessionInfo {
  return { ...x, id: String(x.id ?? ''), user_agent: x.user_agent ?? x.ua }
}

/** 从 Content-Disposition 取文件名：优先 filename*=UTF-8''…，其次 filename="…"。 */
export function dispositionName(h: string | null | undefined): string {
  if (!h) return ''
  const star = /filename\*\s*=\s*(?:UTF-8|utf-8)''([^;]+)/.exec(h)
  if (star) {
    try {
      return decodeURIComponent(star[1].trim().replace(/^"|"$/g, ''))
    } catch {
      /* 落到 filename= */
    }
  }
  const plain = /filename\s*=\s*"([^"]*)"|filename\s*=\s*([^;]+)/.exec(h)
  return plain ? (plain[1] ?? plain[2] ?? '').trim() : ''
}

function page<T>(r: any): Page<T> {
  return { items: itemsOf<T>(r), next_cursor: r?.next_cursor || undefined }
}

// 账号权限在后端是整数，发送时用名字（后端两种都接受，见报告的契约说明）。
function grantsOut(g: PathGrant[]): PathGrant[] {
  return g.map((x) => ({ path: x.path, perm: x.perm }))
}

export const Api = {
  // ---- 系统与登录 ----
  info: () => api.get<Info>('/info', undefined, { local: true }),
  setup: (b: { token: string; username: string; password: string }) => api.post<LoginResult>('/setup', b, { local: true }),
  login: (b: { username: string; password: string }) => api.post<LoginResult>('/auth/login', { ...b, client: 'web' }, { local: true }),
  totp: (b: { code?: string; recovery_code?: string }) => api.post<LoginResult>('/auth/totp', b, { local: true }),
  totpSetup: () => api.post<TotpSetup>('/auth/totp/setup', {}, { local: true }),
  totpConfirm: (code: string) => api.post<{ recovery_codes: string[]; state?: string; csrf?: string }>('/auth/totp/confirm', { code }, { local: true }),
  reauth: (b: { password?: string; code?: string }) => api.post('/auth/reauth', b, { local: true }),
  logout: () => api.post('/auth/logout', {}, { local: true }),

  // ---- 我的 ----
  me: () => api.get<User>('/me').then(normalizeUser),
  updateMe: (b: { display_name?: string; locale?: string }) => api.patch<User>('/me', b),
  changePassword: (b: { current_password: string; new_password: string }) => api.patch<User>('/me', b),
  sessions: async () => itemsOf<any>(await api.get('/me/sessions')).map(normalizeSession),
  revokeSession: (id: string) => api.del(`/me/sessions/${encodeURIComponent(id)}`),
  tokens: async () => itemsOf<any>(await api.get('/me/tokens')).map(normalizeToken),
  /** expires_at 为 null 表示永不过期（tokens.CreateInput.NeverExpire）。 */
  createToken: async (b: { name: string; note?: string; scope: TokenScope; expires_at: string | null }): Promise<TokenCreated> => {
    const r = await api.post<any>('/me/tokens', {
      name: b.name,
      note: b.note,
      scope: { ...b.scope, storages: grantsOut(b.scope.storages), host_paths: grantsOut(b.scope.host_paths) },
      expires_at: b.expires_at || undefined,
      never_expire: b.expires_at === null ? true : undefined,
    })
    return { token: r.token, item: normalizeToken(r.item || r) }
  },
  revokeToken: (id: number) => api.del(`/me/tokens/${id}`),

  // ---- MCP OAuth 授权页（docs/spec.md §13.1） ----
  oauthInfo: (q: OAuthRequest) => api.post<OAuthInfo>('/oauth/authorize-info', q),
  /** grant 为空时表示拒绝；expires_at 为 null 表示永不过期。 */
  oauthConsent: (q: OAuthRequest, grant: TokenScope | null, expires_at: string | null) => api.post<{ redirect: string }>('/oauth/consent', grant
    ? { ...q, approve: true, grant: { ...grant, storages: grantsOut(grant.storages), host_paths: grantsOut(grant.host_paths) },
        expires_at: expires_at || undefined, never_expire: expires_at === null ? true : undefined }
    : { ...q, approve: false }),

  // ---- 驱动与存储 ----
  drivers: async () => itemsOf<DriverInfo>(await api.get('/drivers')),
  storages: async () => itemsOf<StorageInfo>(await api.get('/storages')),
  storage: (id: number) => api.get<StorageInfo>(`/storages/${id}`),
  addStorage: (b: StorageInput) => api.post<StorageInfo>('/storages', b),
  updateStorage: (id: number, b: StorageInput) => api.patch<StorageInfo>(`/storages/${id}`, b),
  removeStorage: (id: number) => api.del(`/storages/${id}`),
  testStorage: (id: number) => api.post<{ ok?: boolean; message?: string }>(`/storages/${id}/test`),
  /** 已有存储重新登录时可带上表单里尚未保存的配置（例如换了登录方式），不必先保存；内核不认识时忽略。 */
  loginStart: (id: number | null, driver?: string, config?: Record<string, unknown>) =>
    id ? api.post<LoginStart>(`/storages/${id}/login/start`, config ? { config } : {}) : api.post<LoginStart>('/storages/login/start', { driver, config }),
  loginPoll: async (id: number | null, session: string, inputs?: Record<string, string>): Promise<AuthStep> => {
    const r = await api.post<any>(id ? `/storages/${id}/login/poll` : '/storages/login/poll', { session, inputs: inputs || {} })
    return (r && r.step) || r
  },

  // ---- 文件 ----
  list: (path: string, opt: { cursor?: string; limit?: number; refresh?: boolean; signal?: AbortSignal } = {}) =>
    api.get('/fs/list', { path, cursor: opt.cursor, limit: opt.limit, refresh: opt.refresh ? 1 : undefined }, { signal: opt.signal }).then((r) => page<Entry>(r)),
  stat: (path: string) => api.get<Entry>('/fs/stat', { path }),
  find: (q: { path: string; name?: string; regex?: string; type?: string; limit?: number; cursor?: string }) =>
    api.get('/fs/find', q).then((r) => page<Entry>(r)),
  mkdir: (path: string) => api.post<Entry>('/fs/mkdir', { path }),
  rename: (path: string, new_name: string) => api.post<Entry>('/fs/rename', { path, new_name }),
  move: (src: string, dst: string, conflict: Conflict) => api.post<OpResult>('/fs/move', { src, dst, conflict }),
  copy: (src: string, dst: string, conflict: Conflict) => api.post<OpResult>('/fs/copy', { src, dst, conflict }),
  remove: (path: string, permanent = false) => api.post('/fs/delete', { path, permanent }),
  /** 删除确认框用：每个条目进哪种回收站、能否彻底删除（只读）。 */
  deleteInfo: (paths: string[]) => api.post<DeleteInfo>('/fs/delete-info', { paths }),
  link: (path: string, expires_seconds: number, download = true) => api.post<Link>('/fs/link', { path, expires_seconds, download }),
  hash: (path: string, algo: string) => api.get<{ hash: string; algo: string }>('/fs/hash', { path, algo }),
  quota: (path: string) => api.get<Quota>('/quota', { path }),
  /** 文件内容地址：download=true 加附件头；否则为隔离的预览（服务端带 CSP sandbox）。 */
  contentURL: (path: string, download = false) => apiURL('/fs/content', { path, download: download ? 1 : undefined }),
  /** 在线播放地址（§15.6）：原文件与网盘转码流。 */
  play: (path: string) => api.post<PlayInfo>('/fs/play', { path }),
  /** 缩略图地址（§15.6）：small 用于列表 / 网格，large 用于预览；v 只用来让浏览器缓存随文件变化而失效。 */
  thumbURL: (path: string, size: 'small' | 'large', v?: string) => apiURL('/fs/thumb', { path, size, v }),
  readText: async (path: string, maxBytes: number) => {
    const res = await request<Response>('GET', '/fs/content', undefined, { query: { path }, raw: true, headers: { Range: `bytes=0-${maxBytes - 1}` } })
    const buf = await res.arrayBuffer()
    const total = Number(res.headers.get('Content-Range')?.split('/')[1] || buf.byteLength)
    return { text: new TextDecoder('utf-8', { fatal: false }).decode(buf), truncated: total > buf.byteLength }
  },
  writeText: (path: string, text: string) =>
    request<Entry>('PUT', '/fs/content', undefined, { query: { path, conflict: 'overwrite' }, body: new Blob([text]), headers: { 'Content-Type': 'application/octet-stream' } }),

  // ---- 访问链接（对象存储，§8.5） ----
  publicLinkInfo: async (path: string): Promise<PublicLinkInfo> => {
    const r = await api.post<PublicLinkInfo>('/fs/public-link/info', { path })
    return { ...r, public: typeof r?.public === 'boolean' ? r.public : null, domains: Array.isArray(r?.domains) ? r.domains : [], max_expires_seconds: Number(r?.max_expires_seconds) || 0 }
  },
  publicLink: (b: PublicLinkInput) => api.post<PublicLinkResult>('/fs/public-link', b),
  /** 流式返回文本 / CSV；参数错误在写出内容之前以 JSON 报错（request 统一转成 ApiError）。 */
  exportPublicLinks: async (b: PublicLinkExportInput): Promise<PublicLinkExport> => {
    const res = await request<Response>('POST', '/fs/public-link/export', b, { raw: true })
    const blob = await res.blob()
    const count = res.headers.get('X-Lemuni-Count')
    return {
      blob,
      filename: dispositionName(res.headers.get('Content-Disposition')) || `links.${b.format}`,
      count: count != null && count !== '' && Number.isFinite(Number(count)) ? Number(count) : null,
      truncated: res.headers.get('X-Lemuni-Truncated') === 'true',
    }
  },

  // ---- 分享 ----
  /** 不带 storage：{items, errors}；带 storage：只列这个存储（失败即报错）。兼容旧服务器直接返回数组 / 只有 items。 */
  shares: async (storage?: string): Promise<ShareList> => {
    const r = await api.get<any>('/shares', { storage })
    return { items: itemsOf<Share>(r), errors: Array.isArray(r?.errors) ? r.errors : [] }
  },
  createShare: (b: { paths: string[]; expires_seconds: number; password?: string }) => api.post<Share>('/shares', b),
  cancelShare: (id: string, storage?: string) => api.del(`/shares/${encodeURIComponent(id)}`, undefined, { query: { storage } }),

  // ---- 打开别人的分享链接（§8.4） ----
  /** 只解析文本里的分享链接，不联网。 */
  parseShare: async (text: string, signal?: AbortSignal) => {
    const r = await api.post<{ links?: ShareLinkRef[] }>('/shares/parse', { text }, { signal })
    return Array.isArray(r?.links) ? r.links : []
  },
  inspectShare: async (q: ShareInspectQuery, signal?: AbortSignal): Promise<ShareInspect> => {
    const r = await api.post<ShareInspect>('/shares/inspect', q, { signal })
    return { ...r, entries: Array.isArray(r?.entries) ? r.entries : [], can_save_to: Array.isArray(r?.can_save_to) ? r.can_save_to : [] }
  },
  /** 转存一律是传输任务（kind=share_save），进度经 /tasks 与事件流。 */
  saveShare: async (b: ShareSaveInput): Promise<Task> => {
    const r = await api.post<any>('/shares/save', b)
    return (r && r.task) || r
  },

  // ---- 传输任务 ----
  tasks: (q: { state?: string; limit?: number; cursor?: string } = {}) => api.get('/tasks', q).then((r) => page<Task>(r)),
  task: (id: string) => api.get<Task>(`/tasks/${encodeURIComponent(id)}`),
  createTask: (spec: TaskSpec) => api.post<Task>('/tasks', spec),
  cancelTask: (id: string) => api.post(`/tasks/${encodeURIComponent(id)}/cancel`),
  retryTask: (id: string) => api.post<Task>(`/tasks/${encodeURIComponent(id)}/retry`),

  // ---- 回收站 ----
  trash: (q: { storage?: string; limit?: number; cursor?: string } = {}) => api.get('/trash', q).then((r) => page<TrashItem>(r)),
  restoreTrash: (id: string, conflict: Conflict = 'rename') => api.post<Entry>(`/trash/${encodeURIComponent(id)}/restore`, { conflict }),
  purgeTrash: (id: string) => api.del(`/trash/${encodeURIComponent(id)}`),

  // ---- 定时任务 ----
  jobs: async () => itemsOf<Job>(await api.get('/jobs')),
  createJob: (j: Partial<Job>) => api.post<Job>('/jobs', j),
  updateJob: (id: number, j: Partial<Job>) => api.patch<Job>(`/jobs/${id}`, j),
  deleteJob: (id: number) => api.del(`/jobs/${id}`),
  runJob: (id: number) => api.post<JobRun>(`/jobs/${id}/run`),
  jobRuns: (id: number, cursor?: string) => api.get(`/jobs/${id}/runs`, { cursor, limit: 50 }).then((r) => page<JobRun>(r)),

  // ---- 挂载 ----
  mounts: async () => itemsOf<Mount>(await api.get('/mounts')),
  createMount: (m: { source: string; mountpoint: string; cache_mode: string; read_only: boolean }) => api.post<Mount>('/mounts', m),
  removeMount: (id: number) => api.del(`/mounts/${id}`),
  freeMount: (id: number, path?: string) => api.post(`/mounts/${id}/free`, { path }),
  pinMount: (id: number, path: string, pinned: boolean) => api.post(`/mounts/${id}/pin`, { path, pinned }),

  // ---- 远程服务器（始终针对本机，不经代理） ----
  remotes: async () => itemsOf<Remote>(await api.get('/remotes', undefined, { local: true })),
  addRemote: (b: { name: string; url: string; username: string; password: string; code: string; confirm_plain_http?: boolean }) =>
    api.post<Remote>('/remotes', b, { local: true }),
  loginRemote: (id: number, b: { password: string; code: string }) => api.post<Remote>(`/remotes/${id}/login`, b, { local: true }),
  removeRemote: (id: number) => api.del(`/remotes/${id}`, undefined, { local: true }),

  // ---- Web 端、设置、升级 ----
  server: () => api.get<ServerStatus>('/server'),
  updateServer: (b: Partial<ServerStatus>) => api.patch<ServerStatus>('/server', b),
  settings: () => api.get<Settings>('/settings'),
  updateSettings: (b: Partial<Settings>) => api.patch<Settings>('/settings', b),
  update: () => api.get<UpdateInfo>('/update'),
  checkUpdate: () => api.post<UpdateInfo>('/update', {}),
  applyUpdate: () => api.post<UpdateInfo>('/update/apply', {}),

  // ---- 账号与授权（管理员） ----
  users: async () => itemsOf<any>(await api.get('/admin/users')).map(normalizeUser),
  createUser: (b: { username: string; password: string; display_name?: string; is_admin?: boolean; can_add_storage?: boolean }) =>
    api.post<User>('/admin/users', b),
  updateUser: (id: number, b: Record<string, unknown>) => api.patch<User>(`/admin/users/${id}`, b),
  deleteUser: (id: number) => api.del(`/admin/users/${id}`),
  grants: async (id: number) => itemsOf<any>(await api.get(`/admin/users/${id}/grants`)).map(normalizeGrant),
  setGrants: (id: number, items: PathGrant[]) => api.put(`/admin/users/${id}/grants`, { items: grantsOut(items) }),

  // ---- 审计 ----
  audit: (q: Record<string, unknown>) => api.get('/admin/audit', q).then((r) => page<AuditEntry>(r)),
  auditExportURL: (q: Record<string, unknown>) => apiURL('/admin/audit/export.csv', q),
}
