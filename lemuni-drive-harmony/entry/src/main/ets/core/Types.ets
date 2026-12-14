// 接口数据类型（docs/spec.md §15，与 lemuni-drive-web/src/api/types.ts 同一份字段）。
// 字段都是可选的：JSON 解析出来什么就是什么，界面用 ?? 取默认值。

/** 统一命名空间里的条目（engine.Entry）。 */
export interface Entry {
  path: string;
  name: string;
  is_dir: boolean;
  size?: number;
  mod_time?: string;
  hashes?: Record<string, string>;
  id?: string;
  mime?: string;
  storage?: string;
  /** 只在根目录与远程服务器目录的条目上有：storage / remote */
  kind?: string;
  driver?: string;
  status?: string;
  /** 驱动私有的展示信息：账号型存储的桶有 region、storage_class、created；缩略图地址（thumb / thumbnail，https） */
  extra?: Record<string, Object>;
}

export interface EntryPage {
  items?: Entry[];
  next_cursor?: string;
}

export interface UserView {
  id?: number;
  username?: string;
  display_name?: string;
  is_admin?: boolean;
}

export interface Info {
  version?: string;
  commit?: string;
  os?: string;
  arch?: string;
  needs_setup?: boolean;
  local_owner?: boolean;
  user?: UserView | null;
  capabilities?: string[];
  public_url?: string;
}

export interface FieldOption {
  value: string;
  label: string;
  label_en?: string;
}

/** 驱动配置表单字段（vfs.Field）。show_if 的值是字符串、布尔或它们的数组，用 Json 工具读。 */
export interface Field {
  key: string;
  label: string;
  label_en?: string;
  type: string;
  required?: boolean;
  secret?: boolean;
  default?: Object | null;
  placeholder?: string;
  help?: string;
  help_en?: string;
  options?: FieldOption[];
  show_if?: Record<string, Object>;
  advanced?: boolean;
  from_auth?: boolean;
  endpoint?: boolean;
}

export interface DriverAuth {
  modes?: string[];
  mode_field?: string;
  webview_modes?: string[];
  /** 登录方式 → 动作（qrcode / webview / paste_cookie / paste_token / device / authorize / none），决定登录按钮文字与图标 */
  mode_actions?: Record<string, string>;
}

export interface DriverInfo {
  id: string;
  name: string;
  name_en?: string;
  group?: string;
  fields?: Field[];
  auth?: DriverAuth | null;
  admin_only?: boolean;
  network?: boolean;
  icon?: string;
  hidden?: boolean;
  /** 存放账号显示名的配置键（from_auth 的非密钥字段），界面显示「已登录：<账号>」 */
  account_field?: string;
  /** 链接能力（spec §8.5）：share 原生分享、public_link 访问链接；旧服务器没有这个字段 */
  links?: string[];
}

export interface StorageInfo {
  id: number;
  name: string;
  driver: string;
  /** 密钥字段为 {"set": true} */
  config?: Record<string, Object>;
  read_only?: boolean;
  hidden_from_ai?: boolean;
  disabled?: boolean;
  status?: string;
  status_message?: string;
  remote_id?: number;
  my_perm?: string;
}

export interface CookieRule {
  domain: string;
  name: string;
}

/** 内嵌官方登录页描述（vfs.WebViewSpec，docs/drivers.md §3.2）。 */
export interface WebViewSpec {
  url?: string;
  user_agent?: string;
  success_cookies?: CookieRule[];
  success_js?: string;
  after_urls?: string[];
  cookie_domains?: string[];
  cookie_urls?: string[];
  timeout_sec?: number;
}

export interface AuthStep {
  kind: string;
  qr_content?: string;
  qr_image?: string;
  url?: string;
  user_code?: string;
  fields?: Field[];
  message?: string;
  status?: string;
  expires_at?: string;
  poll_after?: number;
  webview?: WebViewSpec;
  /** 登录成功（done）时的账号显示名，驱动给不出时为空 */
  account?: string;
}

export interface LoginStart {
  session: string;
  step: AuthStep;
}

export interface TaskSpec {
  kind: string;
  src?: string;
  dst?: string;
  conflict?: string;
}

export interface Task {
  id: string;
  spec?: TaskSpec;
  state: string;
  error?: string;
  files_total?: number;
  files_done?: number;
  files_failed?: number;
  bytes_total?: number;
  bytes_done?: number;
  speed?: number;
  created?: string;
  finished?: string | null;
}

export interface TaskPage {
  items?: Task[];
  next_cursor?: string;
}

export interface TrashItem {
  id: string;
  path: string;
  is_dir?: boolean;
  size?: number;
  deleted_by?: string;
  source?: string;
  deleted_at?: string;
  expires_at?: string;
}

export interface TrashPage {
  items?: TrashItem[];
  next_cursor?: string;
}

export interface Remote {
  id: number;
  name: string;
  url: string;
  username?: string;
  status?: string;
  status_message?: string;
  is_admin?: boolean;
  last_seen?: string | null;
}

export interface ServerStatus {
  enabled?: boolean;
  running?: boolean;
  listen?: string;
  public_url?: string;
  trusted_proxies?: string[];
  allow_plain_http?: boolean;
  private_only?: boolean;
  error?: string;
  needs_setup?: boolean;
  setup_token?: string;
  pinned?: string[];
  can_toggle?: boolean;
  has_ui?: boolean;
}

export interface SetupResult {
  state?: string;
  user_id?: number;
  secret?: string;
  otpauth_uri?: string;
}

export interface RecoveryCodes {
  recovery_codes?: string[];
}

export interface Settings {
  trash_retention_days?: number;
  timezone?: string;
  task_concurrency?: number;
  allow_user_storages?: boolean;
}

export interface PathGrant {
  path: string;
  /** 名字（read / write / delete / manage），旧数据可能是 1–4 的整数 */
  perm: Object;
}

export interface TokenScope {
  storages?: PathGrant[];
  host_paths?: PathGrant[];
  manage?: boolean;
  purge?: boolean;
}

export interface McpToken {
  id: number;
  name: string;
  note?: string;
  prefix?: string;
  token_hint?: string;
  scope?: TokenScope;
  expires_at?: string | null;
  expires?: string | null;
  created?: string;
  last_used?: string | null;
}

export interface TokenCreated {
  token?: string;
  item?: McpToken;
}

export interface Link {
  url?: string;
  expires?: string;
}

export interface Share {
  id?: string;
  url?: string;
  password?: string;
  paths?: string[];
  /** 永久有效时为空或零值时间（0001-01-01） */
  expires?: string;
  created?: string;
  /** 所属存储（GET /shares 的结果里有） */
  storage?: string;
}

/** GET /shares 里某个存储列出失败的说明。 */
export interface ShareListError {
  storage?: string;
  code?: string;
  message?: string;
}

/** GET /shares（不带 storage）的结果。 */
export interface ShareList {
  items?: Share[];
  errors?: ShareListError[];
}

/** 访问链接可用的域名（vfs.LinkDomain，spec §8.5）。 */
export interface LinkDomain {
  host: string;
  scheme?: string;
  /** default / accelerate / custom_origin / website / cdn / manual */
  kind?: string;
  signable?: boolean;
  default?: boolean;
  note?: string;
  note_en?: string;
}

/** POST /fs/public-link/info 的返回。public 为 null 表示判断不了；max_expires_seconds 为 0 表示不限。 */
export interface PublicLinkInfo {
  public?: boolean | null;
  public_source?: string;
  domains?: LinkDomain[];
  max_expires_seconds?: number;
  warnings?: string[];
  warnings_en?: string[];
}

/** POST /fs/public-link 的返回。 */
export interface PublicLinkResult {
  url?: string;
  domain?: string;
  signed?: boolean;
  expires?: string;
  public?: boolean | null;
}

export interface Quota {
  total?: number;
  used?: number;
  free?: number;
}

export interface HashResult {
  hash?: string;
  algo?: string;
}

export interface OpResult {
  entry?: Entry;
  task?: Task;
}

export interface ItemsOf<T> {
  items?: T[];
}
