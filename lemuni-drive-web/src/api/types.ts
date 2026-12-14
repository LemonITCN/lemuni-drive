// 接口数据类型。与 lemuni-drive-core 的 internal/vfs/vfs.go、internal/engine/contract.go 字段一一对应；
// 契约里没有固定的部分（任务、定时任务、挂载、账号等资源的字段）按 docs/spec.md §15 的约定定义，
// 后端实现时以本文件与 docs/spec.md 为准对齐。

export type PermName = 'none' | 'read' | 'write' | 'delete' | 'manage'

/** 统一命名空间里的条目（engine.Entry）。 */
export interface Entry {
  path: string
  name: string
  is_dir: boolean
  size: number
  mod_time: string
  hashes?: Record<string, string>
  id?: string
  mime?: string
  extra?: Record<string, unknown>
  storage?: string
  /** 只在根目录与远程服务器目录的条目上有。 */
  kind?: 'storage' | 'remote'
  driver?: string
  status?: string
  pinned?: boolean
  cached?: boolean
}

/** POST /fs/play 的返回（§15.6）。网页端只用 path（相对地址）。 */
export interface PlayURLs {
  url?: string
  path: string
}
export interface PlayStream extends PlayURLs {
  id: string
  label: string
  width?: number
  height?: number
}
export interface PlayInfo {
  name: string
  size: number
  mime?: string
  expires?: string
  original?: PlayURLs
  streams: PlayStream[]
  default?: string
  transcoding?: boolean
}

export interface Page<T> {
  items: T[]
  next_cursor?: string
}

export interface User {
  id: number
  username: string
  display_name?: string
  is_admin: boolean
  totp_enabled: boolean
  recovery_left?: number
  can_add_storage?: boolean
  disabled?: boolean
  locale?: string
  locked_until?: string | null
  must_change_password?: boolean
  created?: string
  last_login?: string | null
}

export type AuthState = 'ok' | 'totp_required' | 'totp_setup_required'

export interface Info {
  version: string
  os?: string
  arch?: string
  /** Web 端尚未初始化（需要初始化令牌 + 创建管理员）。 */
  needs_setup?: boolean
  /** 经本机控制通道访问（桌面客户端内嵌时）。 */
  local_owner?: boolean
  user?: User | null
  /** 当前会话的登录阶段：已登录但未完成两步验证 / 未绑定时不为 ok。 */
  auth_state?: AuthState | ''
  csrf?: string
  capabilities?: string[]
  /** 服务端判定当前连接是公网明文 HTTP（allow_plain_http 开启时）。 */
  plain_http?: boolean
  public_url?: string
}

export interface LoginResult {
  state: AuthState
  csrf?: string
  user?: User
}

export interface TotpSetup {
  secret: string
  otpauth_uri: string
}

// ---- 驱动与存储 ----

export interface FieldOption {
  value: string
  label: string
  label_en: string
}

export interface Field {
  key: string
  label: string
  label_en: string
  type: 'text' | 'password' | 'number' | 'bool' | 'select' | 'textarea' | 'path'
  required?: boolean
  secret?: boolean
  default?: unknown
  placeholder?: string
  help?: string
  help_en?: string
  options?: FieldOption[]
  show_if?: Record<string, unknown>
  advanced?: boolean
  from_auth?: boolean
  endpoint?: boolean
}

export type ModeAction = 'qrcode' | 'webview' | 'paste_cookie' | 'paste_token' | 'device' | 'authorize' | 'none'

export interface DriverInfo {
  id: string
  name: string
  name_en: string
  group: 'netdisk' | 'object' | 'protocol' | 'local' | 'lemuni' | string
  fields: Field[]
  /** webview_modes：需要客户端内嵌官方登录页的方式，Web 界面不显示（docs/drivers.md §3.2）。 */
  /**
   * mode_actions：登录方式 → 界面动作（qrcode / webview / paste_cookie / paste_token / device / authorize / none），
   * 决定登录按钮的文字与图标；没有该键时按方式名推断（lib/driverForm.ts loginAction）。
   */
  auth?: { modes: string[]; mode_field?: string; webview_modes?: string[]; mode_actions?: Record<string, ModeAction> } | null
  admin_only?: boolean
  network: boolean
  icon: string
  hidden?: boolean
  /** 存放账号显示名的配置键（from_auth 的非密钥字段）；界面在登录按钮旁显示「已登录：<账号>」。 */
  account_field?: string
  /**
   * 链接能力（docs/spec.md §8.5）：share（原生分享）、public_link（访问链接）。内核省略空值，
   * 所以整张驱动表都没有这个字段时是旧服务器（界面保持「分享…」总显示），见 lib/linkCaps.ts。
   */
  links?: string[]
}

export interface StorageInfo {
  id: number
  name: string
  driver: string
  /** 密钥字段替换为 {"set": true}。 */
  config: Record<string, unknown>
  owner_id: number
  read_only: boolean
  hidden_from_ai: boolean
  disabled: boolean
  status: string
  status_message?: string
  remote_id?: number
  my_perm: PermName
  created: string
  updated: string
}

export interface StorageInput {
  name?: string
  driver?: string
  config?: Record<string, unknown>
  read_only?: boolean
  hidden_from_ai?: boolean
  disabled?: boolean
  auth_session?: string
}

export interface AuthStep {
  kind: 'qrcode' | 'url' | 'input' | 'webview' | 'done' | 'failed' | 'expired'
  qr_content?: string
  qr_image?: string
  url?: string
  user_code?: string
  fields?: Field[]
  message?: string
  status?: string
  /** kind=done 时的账号显示名（引擎按 DriverInfo.account_field 回填），为空时只显示「已登录」。 */
  account?: string
  expires_at?: string
  /** Go 的 time.Duration 序列化为纳秒；兼容秒数与毫秒数，见 lib/format.ts pollDelayMs。 */
  poll_after?: number
  /** kind=webview 时的内嵌登录页描述；Web 界面无法内嵌别人的登录页，只提示改用客户端或别的方式。 */
  webview?: WebViewSpec
}

export interface WebViewSpec {
  url: string
  user_agent?: string
  success_cookies?: { domain: string; name: string }[]
  success_js?: string
  after_urls?: string[]
  cookie_domains?: string[]
  cookie_urls?: string[]
  timeout_sec?: number
}

export interface LoginStart {
  session: string
  step: AuthStep
}

// ---- 文件操作 ----

export type Conflict = 'error' | 'overwrite' | 'skip' | 'rename'

export interface Link {
  url: string
  header?: Record<string, string[]>
  expires?: string
}

export interface Share {
  id: string
  url: string
  password?: string
  paths: string[]
  expires?: string
  created?: string
  storage?: string
}

/** GET /shares（不带 storage）：遍历声明了 share 的本机存储；某个存储失败时进 errors，不影响其他存储。 */
export interface ShareList {
  items: Share[]
  errors: { storage: string; code: string; message: string }[]
}

// ---- 访问链接（docs/spec.md §8.5，internal/vfs/publiclink.go） ----

export type LinkDomainKind = 'default' | 'accelerate' | 'custom_origin' | 'website' | 'cdn' | 'manual'

export interface LinkDomain {
  host: string
  scheme: string
  kind: LinkDomainKind | string
  signable: boolean
  default?: boolean
  note?: string
  note_en?: string
}

/** POST /fs/public-link/info。public 为 null 表示判断不了；max_expires_seconds 为 0 表示不限。 */
export interface PublicLinkInfo {
  public: boolean | null
  public_source?: string
  domains: LinkDomain[]
  max_expires_seconds: number
  warnings?: string[]
  warnings_en?: string[]
}

export interface PublicLinkInput {
  path: string
  domain?: string
  signed: boolean
  expires_seconds?: number
  download?: boolean
}

/** POST /fs/public-link。expires 只在带签名时有；public 是这次顺带判断的结果。 */
export interface PublicLinkResult {
  url: string
  domain: string
  signed: boolean
  expires?: string
  public: boolean | null
}

export interface PublicLinkExportInput {
  path: string
  domain?: string
  signed: boolean
  expires_seconds?: number
  format: 'txt' | 'csv'
  recursive: boolean
}

/** 导出结果：文件内容 + 文件名 + 响应头里的数量与是否截断。 */
export interface PublicLinkExport {
  blob: Blob
  filename: string
  count: number | null
  truncated: boolean
}

export interface Quota {
  total: number
  used: number
  free: number
  trash: number
}

/** move / copy 的返回：同步完成给 entry，转为传输任务给 task。 */
export interface OpResult {
  entry?: Entry
  task?: Task
}

export interface UploadSession {
  id: string
  path: string
  size: number
  offset: number
  part_size?: number
  expires?: string
}

// ---- 传输任务 ----

export type TaskKind = 'share_save' | 'copy' | 'move' | 'upload' | 'download' | 'fetch_url' | 'delete' | 'sync'
export type TaskState = 'queued' | 'running' | 'done' | 'failed' | 'canceled'

export interface TaskSpec {
  kind: TaskKind
  src: string
  dst: string
  conflict?: Conflict
  include?: string[]
  exclude?: string[]
  delete_source?: boolean
  mirror?: boolean
}

export interface Task {
  id: string
  spec: TaskSpec
  state: TaskState
  error?: string
  files_total: number
  files_done: number
  files_skipped: number
  files_failed: number
  bytes_total: number
  bytes_done: number
  speed: number
  failures?: { path: string; error: string }[]
  created: string
  started?: string | null
  finished?: string | null
  user_id: number
  source: string
  job_id?: number
}

// ---- 打开别人的分享链接（docs/spec.md §8.4，internal/vfs/share.go） ----

/** /shares/parse 识别出的一个链接（只解析文本，不联网）。 */
export interface ShareLinkRef {
  /** 驱动 ID（baidu、aliyundrive、quark、uc、cloud115、pan123、tianyi……；不支持的网盘也有 ID）。 */
  provider: string
  provider_name: string
  /** false：识别出是哪个网盘，但暂不支持打开。 */
  supported: boolean
  /** 规范化地址（不含提取码）。 */
  url: string
  id: string
  /** 地址参数或附近文本里带了提取码。 */
  has_password: boolean
  sub_path?: string
}

export interface ShareInfo {
  title?: string
  owner?: string
  created?: string | null
  expires?: string | null
  /** 网盘直接给出的统计，没有时为 -1。 */
  file_count: number
  total_size: number
}

/** 分享里的一个条目：path 是分享内路径（以 / 开头）。 */
export interface ShareEntry {
  path: string
  name: string
  is_dir: boolean
  /** 目录为 -1（未知）。 */
  size: number
  mod_time?: string
  hashes?: Record<string, string>
  id: string
  thumb?: string
}

export interface ShareInspectQuery {
  text: string
  password?: string
  index?: number
  path?: string
  cursor?: string
  depth?: number
  max_entries?: number
  via_storage?: string
}

export interface ShareInspect {
  provider: string
  provider_name: string
  link: string
  info: ShareInfo
  path: string
  entries: ShareEntry[]
  next_cursor?: string
  truncated?: boolean
  stats?: { files: number; dirs: number; size: number }
  /** 打开所用的存储名，或 anonymous。 */
  opened_via: string
  /** 调用者有写权限、能直接（网盘服务端）转存的同网盘存储名。 */
  can_save_to: string[]
}

export interface ShareSaveInput {
  text: string
  password?: string
  index?: number
  paths?: string[]
  all?: boolean
  include?: string[]
  exclude?: string[]
  /** 统一路径 /<存储>/<目录>，不存在时创建。 */
  target: string
  conflict?: Conflict
  /** 跨网盘时的中转存储（同网盘可写存储）。 */
  via_storage?: string
}

/** 删除前的回收站方式：native 网盘自带 / emulated LemuniDrive 模拟（.lemuni-trash）/ off 已关闭 / mixed 多个条目不同。 */
export type TrashMode = 'native' | 'emulated' | 'off' | 'mixed'

/** POST /fs/delete-info 的结果（docs/spec.md §8.3）。 */
export interface DeleteInfo {
  mode: TrashMode
  days: number
  can_purge: boolean
  items: { path: string; mode: TrashMode; days: number; can_purge: boolean }[]
}

export interface TrashItem {
  id: string
  path: string
  is_dir: boolean
  size: number
  deleted_by: string
  source: string
  deleted_at: string
  expires_at: string
}

// ---- 定时任务（§17） ----

export type JobKind = 'copy' | 'sync' | 'backup' | 'upload'

export interface Job {
  id: number
  name: string
  kind: JobKind
  src: string
  dst: string
  enabled: boolean
  /** 5 段 cron；与 interval 二选一。 */
  cron?: string
  /** 间隔秒数。 */
  interval?: number
  conflict?: Conflict
  include?: string[]
  exclude?: string[]
  min_size?: number
  max_size?: number
  /** 只处理最近 N 小时内修改的文件（0 不限）。 */
  modified_within_hours?: number
  mirror?: boolean
  keep_count?: number
  keep_days?: number
  delete_source?: boolean
  last_run?: string | null
  last_state?: string
  next_run?: string | null
  created?: string
}

export interface JobRun {
  id: number
  job_id: number
  state: 'running' | 'done' | 'failed' | 'canceled'
  started: string
  finished?: string | null
  files: number
  bytes: number
  failed: number
  error?: string
  failures?: { path: string; error: string }[]
  task_id?: string
}

// ---- 挂载（§9） ----

export interface Mount {
  id: number
  source: string
  mountpoint: string
  cache_mode: 'full' | 'writes' | 'off'
  read_only: boolean
  /** fuse / nfs / winfsp / webdav / placeholder */
  kind?: string
  status: string
  error?: string
  cache_used?: number
  pending_uploads?: number
}

// ---- 远程服务器（§11） ----

export interface Remote {
  id: number
  name: string
  url: string
  username: string
  status: string
  status_message?: string
  is_admin?: boolean
  created?: string
  last_seen?: string | null
}

// ---- Web 端、设置、升级 ----

export interface ServerStatus {
  enabled: boolean
  running?: boolean
  listen: string
  public_url?: string
  trusted_proxies?: string[]
  allow_plain_http?: boolean
  private_only?: boolean
  error?: string
  /** 只有本机所有者（本机控制通道）能改开关。 */
  can_toggle?: boolean
}

export interface Settings {
  trash_retention_days?: number
  timezone?: string
  update_check?: boolean
  auto_update?: boolean
  allow_user_storages?: boolean
  local_allowed_roots?: string[]
  log_level?: string
  cache_max_size?: number
  task_concurrency?: number
  ai_default_scope?: TokenScope
  [k: string]: unknown
}

export interface UpdateInfo {
  current: string
  latest?: string
  available: boolean
  notes?: string
  published_at?: string
  url?: string
  checked_at?: string
  auto_update?: boolean
  applying?: boolean
}

// ---- 账号、令牌、审计 ----

export interface PathGrant {
  path: string
  perm: PermName
}

export interface TokenScope {
  storages: PathGrant[]
  host_paths: PathGrant[]
  manage: boolean
  purge: boolean
}

export interface McpToken {
  id: number
  /** pat = 个人访问令牌；oauth = AI 客户端经 OAuth 授权得到的授权（名称为客户端名称）。 */
  kind?: 'pat' | 'oauth' | string
  client_id?: string
  name: string
  note?: string
  prefix?: string
  scope: TokenScope
  expires_at?: string | null
  created: string
  last_used?: string | null
  last_ip?: string
}

/** /oauth/authorize 的查询参数，授权页原样转交给后端。 */
export interface OAuthRequest {
  response_type: string
  client_id: string
  redirect_uri: string
  state?: string
  scope?: string
  code_challenge: string
  code_challenge_method: string
  resource?: string
}

export interface OAuthInfo {
  ok: boolean
  error?: string
  error_description?: string
  client_id?: string
  client_name?: string
  username?: string
  can_host?: boolean
  redirect_host?: string
  /** 请求有误但回调地址可信时，带错误跳回客户端的地址。 */
  redirect?: string
  default_expires_days?: number
}

export interface TokenCreated {
  token: string
  item: McpToken
}

export interface SessionInfo {
  id: string
  kind: 'web' | 'device' | string
  client?: string
  ip?: string
  user_agent?: string
  created: string
  last_seen?: string
  current?: boolean
}

export interface AuditEntry {
  id: number
  time: string
  user?: string
  user_id?: number
  token_id?: number
  source: string
  ip?: string
  action: string
  path?: string
  size?: number
  result: string
  detail?: string
}

/** 事件流（§15.3）。 */
export interface ServerEvent {
  type: string
  data: any
}
