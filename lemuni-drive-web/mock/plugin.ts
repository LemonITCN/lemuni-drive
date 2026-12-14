// 开发用的模拟接口：没有后端时也能跑通界面主要流程（npm run dev:mock）。
// 只在 vite dev 中生效（apply: 'serve'），vite.config.ts 只在 LEMUNI_MOCK=1 时加载，不会进入构建产物。
// 数据全部在内存里，重启 dev server 即复原。两步验证码任意 6 位数字都通过；初始化令牌为 mock-setup-token。
// LEMUNI_MOCK_OWNER=1 时模拟本机所有者（免登录，便于离屏截图自测）。「nas-webdav/照片」故意慢 1.5 秒，用来看加载骨架。
// 打开分享链接（/shares/*）的固定数据在 mock/shares.ts；访问链接（/fs/public-link*）与「我的分享」在 mock/publicLinks.ts。
import type { Plugin } from 'vite'
import type { IncomingMessage, ServerResponse } from 'node:http'
import { randomBytes } from 'node:crypto'
import { handleShares } from './shares'
import { exportText, listShares, makeLink, resolve as resolveLink, seedShares, type MockShare } from './publicLinks'

type Json = Record<string, any>

interface Node {
  path: string
  name: string
  is_dir: boolean
  size: number
  mod_time: string
  mime?: string
  data?: Buffer
  extra?: Json
}

const now = () => new Date().toISOString()
const id = () => randomBytes(8).toString('hex')

// ---------------- 状态 ----------------
const state = {
  needsSetup: true,
  user: null as Json | null,
  authState: '' as '' | 'ok' | 'totp_required' | 'totp_setup_required',
  csrf: id(),
  users: [] as Json[],
  storages: [] as Json[],
  files: new Map<string, Node>(),
  tasks: [] as Json[],
  trash: [] as Json[],
  jobs: [] as Json[],
  runs: [] as Json[],
  mounts: [] as Json[],
  remotes: [] as Json[],
  tokens: [] as Json[],
  audit: [] as Json[],
  shares: [] as MockShare[],
  uploads: new Map<string, { path: string; size: number; offset: number; chunks: Buffer[]; conflict: string }>(),
  logins: new Map<string, { started: number; storageId: number; driver: string }>(),
  server: { enabled: true, running: true, listen: '127.0.0.1:7800', public_url: '', trusted_proxies: [] as string[], allow_plain_http: false, private_only: true, can_toggle: true },
  settings: {
    timezone: 'Asia/Shanghai', trash_retention_days: 30, allow_user_storages: true, local_allowed_roots: [] as string[], task_concurrency: 4, update_check: true, auto_update: false,
    ai_default_scope: { storages: [{ path: '/', perm: 'delete' }], host_paths: [{ path: '~', perm: 'write' }], manage: false, purge: false },
  } as Json,
  sseClients: new Set<ServerResponse>(),
  seq: 1,
}

/** 对象存储的「访问域名」配置项（objfs.LinkDomainsField，docs/spec.md §8.5）。 */
const linkDomainsField = {
  key: 'link_domains', label: '访问域名', label_en: 'Access domains', type: 'textarea', advanced: true, placeholder: 'https://files.example.com',
  help: '生成访问链接时可选的其他域名，每行一个（例如 CDN 或自定义域名）。自动发现不到的域名在这里补充。',
  help_en: 'Extra domains offered when creating access links, one per line (for example a CDN or custom domain) that cannot be discovered automatically.',
}

const drivers: Json[] = [
  {
    id: 'local', name: '本机目录', name_en: 'Local folder', group: 'local', network: false, icon: 'local', admin_only: true,
    fields: [{ key: 'root', label: '目录', label_en: 'Folder', type: 'path', required: true, placeholder: '/srv/data', help: '服务器上的绝对路径', help_en: 'Absolute path on the server' }],
  },
  {
    id: 's3', name: 'S3 兼容', name_en: 'S3 compatible', group: 'object', network: true, icon: 's3',
    fields: [
      { key: 'preset', label: '服务商', label_en: 'Provider', type: 'select', default: 'aws', options: [
        { value: 'aws', label: 'AWS S3', label_en: 'AWS S3' }, { value: 'r2', label: 'Cloudflare R2', label_en: 'Cloudflare R2' }, { value: 'minio', label: 'MinIO', label_en: 'MinIO' }, { value: 'custom', label: '自定义', label_en: 'Custom' }] },
      { key: 'endpoint', label: '端点', label_en: 'Endpoint', type: 'text', endpoint: true, show_if: { preset: ['minio', 'custom', 'r2'] }, placeholder: 'https://s3.example.com', required: true },
      { key: 'region', label: '区域', label_en: 'Region', type: 'text', default: 'us-east-1' },
      { key: 'bucket', label: '存储桶', label_en: 'Bucket', type: 'text', required: true, endpoint: true },
      { key: 'access_key_id', label: 'Access Key ID', label_en: 'Access Key ID', type: 'text', required: true },
      { key: 'secret_access_key', label: 'Secret Access Key', label_en: 'Secret Access Key', type: 'password', secret: true, required: true },
      { key: 'prefix', label: '根前缀', label_en: 'Root prefix', type: 'text', advanced: true, help: '只使用存储桶里这个前缀下的对象', help_en: 'Only use objects under this prefix' },
      { key: 'path_style', label: '路径风格访问', label_en: 'Path-style access', type: 'bool', advanced: true, default: false },
      { key: 'part_size_mb', label: '分片大小（MB）', label_en: 'Part size (MB)', type: 'number', advanced: true, default: 16 },
      linkDomainsField,
    ],
    links: ['public_link'],
  },
  {
    id: 'oss', name: '阿里云 OSS', name_en: 'Alibaba Cloud OSS', group: 'object', network: true, icon: 'oss',
    fields: [
      { key: 'region', label: '地域', label_en: 'Region', type: 'text', required: true, placeholder: 'cn-hangzhou', endpoint: true },
      { key: 'bucket', label: 'Bucket', label_en: 'Bucket', type: 'text', required: true, endpoint: true },
      { key: 'access_key_id', label: 'AccessKey ID', label_en: 'AccessKey ID', type: 'text', required: true },
      { key: 'access_key_secret', label: 'AccessKey Secret', label_en: 'AccessKey Secret', type: 'password', secret: true, required: true },
      { key: 'internal', label: '使用内网端点', label_en: 'Use internal endpoint', type: 'bool', advanced: true },
      linkDomainsField,
    ],
    links: ['public_link'],
  },
  { id: 'cos', name: '腾讯云 COS', name_en: 'Tencent Cloud COS', group: 'object', network: true, icon: 'cos', fields: [
    { key: 'region', label: '地域', label_en: 'Region', type: 'text', required: true, placeholder: 'ap-guangzhou', endpoint: true },
    { key: 'bucket', label: '存储桶', label_en: 'Bucket', type: 'text', required: true, placeholder: 'name-1250000000', endpoint: true },
    { key: 'secret_id', label: 'SecretId', label_en: 'SecretId', type: 'text', required: true },
    { key: 'secret_key', label: 'SecretKey', label_en: 'SecretKey', type: 'password', secret: true, required: true },
    linkDomainsField,
  ], links: ['public_link'] },
  {
    id: 'baidu', links: ['share'], name: '百度网盘', name_en: 'Baidu Netdisk', group: 'netdisk', network: true, icon: 'baidu', account_field: 'username',
    auth: { modes: ['web_qrcode', 'openapi_device'], mode_field: 'login_mode', mode_actions: { web_qrcode: 'qrcode', openapi_device: 'device' } },
    fields: [
      { key: 'login_mode', label: '登录方式', label_en: 'Sign-in method', type: 'select', default: 'web_qrcode', options: [
        { value: 'web_qrcode', label: '网页扫码', label_en: 'Web QR code' }, { value: 'openapi_device', label: '开放平台设备码', label_en: 'Open platform device code' }],
        help: '网页扫码使用百度网盘 App 扫码；开放平台需要填写自己的 AppKey。', help_en: 'Web QR uses the Baidu Netdisk app; the open platform requires your own AppKey.' },
      { key: 'app_key', label: 'AppKey', label_en: 'AppKey', type: 'text', required: true, show_if: { login_mode: 'openapi_device' } },
      { key: 'secret_key', label: 'SecretKey', label_en: 'SecretKey', type: 'password', secret: true, required: true, show_if: { login_mode: 'openapi_device' } },
      { key: 'cookie', label: 'Cookie', label_en: 'Cookie', type: 'password', secret: true, from_auth: true },
      { key: 'refresh_token', label: 'refresh_token', label_en: 'refresh_token', type: 'password', secret: true, from_auth: true },
      { key: 'username', label: '百度账号', label_en: 'Account', type: 'text', from_auth: true },
      { key: 'root', label: '根目录', label_en: 'Root folder', type: 'text', default: '/', advanced: true },
    ],
  },
  {
    id: 'aliyundrive', links: ['share'], name: '阿里云盘', name_en: 'Aliyun Drive', group: 'netdisk', network: true, icon: 'aliyundrive', auth: { modes: ['web_qrcode'] },
    fields: [{ key: 'refresh_token', label: 'refresh_token', label_en: 'refresh_token', type: 'password', secret: true, from_auth: true }, { key: 'drive', label: '空间', label_en: 'Drive', type: 'select', default: 'resource', options: [{ value: 'resource', label: '资源库', label_en: 'Resources' }, { value: 'backup', label: '备份盘', label_en: 'Backup' }] }],
  },
  {
    id: 'quark', links: ['share'], name: '夸克网盘', name_en: 'Quark Drive', group: 'netdisk', network: true, icon: 'quark', account_field: 'nickname', auth: { modes: ['web_qrcode'] },
    fields: [{ key: 'cookie', label: 'Cookie', label_en: 'Cookie', type: 'password', secret: true, from_auth: true }, { key: 'nickname', label: '夸克账号', label_en: 'Account', type: 'text', from_auth: true }],
  },
  { id: 'cos_account', name: '腾讯云账号', name_en: 'Tencent Cloud account', group: 'object', network: true, icon: 'cos', links: ['public_link'], fields: [
    { key: 'secret_id', label: 'SecretId', label_en: 'SecretId', type: 'text', required: true },
    { key: 'secret_key', label: 'SecretKey', label_en: 'SecretKey', type: 'password', secret: true, required: true },
    linkDomainsField,
  ] },
  { id: 'webdav', name: 'WebDAV', name_en: 'WebDAV', group: 'protocol', network: true, icon: 'webdav', fields: [
    { key: 'url', label: '地址', label_en: 'URL', type: 'text', required: true, endpoint: true, placeholder: 'https://dav.jianguoyun.com/dav/' },
    { key: 'username', label: '用户名', label_en: 'Username', type: 'text' },
    { key: 'password', label: '密码', label_en: 'Password', type: 'password', secret: true },
  ] },
  { id: 'sftp', name: 'SFTP', name_en: 'SFTP', group: 'protocol', network: true, icon: 'sftp', fields: [
    { key: 'host', label: '主机', label_en: 'Host', type: 'text', required: true, endpoint: true },
    { key: 'port', label: '端口', label_en: 'Port', type: 'number', default: 22, endpoint: true },
    { key: 'username', label: '用户名', label_en: 'Username', type: 'text', required: true },
    { key: 'auth', label: '认证方式', label_en: 'Authentication', type: 'select', default: 'password', options: [{ value: 'password', label: '密码', label_en: 'Password' }, { value: 'key', label: '私钥', label_en: 'Private key' }] },
    { key: 'password', label: '密码', label_en: 'Password', type: 'password', secret: true, show_if: { auth: 'password' } },
    { key: 'private_key', label: '私钥', label_en: 'Private key', type: 'textarea', secret: true, show_if: { auth: 'key' } },
    { key: 'root', label: '根目录', label_en: 'Root', type: 'path', default: '/', advanced: true },
  ] },
  { id: 'lemuni', name: 'LemuniDrive 服务器', name_en: 'LemuniDrive server', group: 'lemuni', network: true, icon: 'lemuni', hidden: true, fields: [], links: ['share'] },
]

function seed() {
  const add = (p: string, isDir: boolean, size = 0, text?: string, mime?: string, extra?: Json) => {
    const data = text !== undefined ? Buffer.from(text) : undefined
    state.files.set(p.toLowerCase(), { path: p, name: p.split('/').pop()!, is_dir: isDir, size: data ? data.length : size, mod_time: new Date(Date.now() - Math.random() * 30 * 864e5).toISOString(), mime, data, extra })
  }
  state.storages = [
    { id: 1, name: 'oss-prod', driver: 'oss', config: { region: 'cn-hangzhou', bucket: 'prod-releases', access_key_id: 'LTAI5t...', access_key_secret: { set: true }, internal: false }, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: now(), updated: now() },
    { id: 2, name: '百度网盘', driver: 'baidu', config: { login_mode: 'web_qrcode', cookie: { set: true }, root: '/' }, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'auth_expired', status_message: 'Cookie 已失效', my_perm: 'manage', created: now(), updated: now() },
    { id: 5, name: '百度网盘-工作', driver: 'baidu', config: { login_mode: 'web_qrcode', cookie: { set: true }, username: 'lin_work', root: '/' }, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: now(), updated: now() },
    { id: 6, name: '夸克', driver: 'quark', config: { cookie: { set: true }, nickname: '夸克用户_me' }, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: now(), updated: now() },
    { id: 4, name: '腾讯云', driver: 'cos_account', config: { secret_id: 'AKID...', secret_key: { set: true } }, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: now(), updated: now() },
    { id: 3, name: 'nas-webdav', driver: 'webdav', config: { url: 'http://192.168.1.10:5005/', username: 'me', password: { set: true } }, owner_id: 1, read_only: true, hidden_from_ai: true, disabled: false, status: 'ok', my_perm: 'manage', created: now(), updated: now() },
  ]
  add('/oss-prod', true)
  add('/oss-prod/releases', true)
  add('/oss-prod/releases/v1.2.0', true)
  add('/oss-prod/releases/v1.2.0/lemuni-drive-linux-amd64.tar.gz', false, 18_234_112)
  add('/oss-prod/releases/README.md', false, 0, '# 发布目录\n\n这里存放 **正式版** 安装包。\n\n- Linux：`tar.gz`\n- macOS：`dmg`\n\n```sh\nsha256sum -c SHA256SUMS\n```\n\n> 链接只允许 https：[官网](https://github.com/LemonITCN/lemuni-drive) 与 [危险链接](javascript:alert(1))\n\n<script>alert("不会执行")</script>\n')
  add('/oss-prod/releases/SHA256SUMS', false, 0, 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  lemuni-drive-linux-amd64.tar.gz\n')
  add('/oss-prod/logs', true)
  add('/oss-prod/logs/app-2026-12-01.log', false, 0, Array.from({ length: 200 }, (_, i) => `2026-12-01T02:00:${String(i % 60).padStart(2, '0')}Z INFO 请求处理完成 id=${i}`).join('\n'))
  add('/oss-prod/config.json', false, 0, JSON.stringify({ name: 'demo', replicas: 3, features: ['mcp', 'mount'] }, null, 2), 'application/json')
  add('/oss-prod/cover.svg', false, 0, '<svg xmlns="http://www.w3.org/2000/svg" width="320" height="200"><rect width="320" height="200" fill="#2f6fde"/><text x="20" y="110" font-size="28" fill="#fff">LemuniDrive</text></svg>', 'image/svg+xml')
  add('/腾讯云', true)
  add('/腾讯云/site-static-1250000000', true, 0, undefined, undefined, { region: 'ap-guangzhou', storage_class: 'STANDARD', created: '2024-03-02T08:00:00Z' })
  add('/腾讯云/backup-cold-1250000000', true, 0, undefined, undefined, { region: 'ap-shanghai', storage_class: 'ARCHIVE', created: '2023-11-20T08:00:00Z' })
  add('/腾讯云/media-1250000000', true, 0, undefined, undefined, { region: 'ap-beijing', storage_class: 'STANDARD_IA', created: '2025-06-18T08:00:00Z' })
  add('/腾讯云/site-static-1250000000/index.html', false, 0, '<!doctype html><title>demo</title>', 'text/html')
  add('/百度网盘', true)
  add('/百度网盘/我的资源', true)
  add('/百度网盘-工作', true)
  add('/百度网盘-工作/我的资源', true)
  add('/百度网盘-工作/我的资源/课程', true)
  add('/百度网盘-工作/我的资源/课程/往期课程.zip', false, 1_240_000_000)
  add('/百度网盘-工作/工作文档', true)
  add('/夸克', true)
  add('/夸克/来自：分享', true)
  add('/夸克/影视', true)
  add('/nas-webdav', true)
  add('/nas-webdav/照片', true)
  add('/nas-webdav/文档', true)
  add('/nas-webdav/空文件夹', true)
  add('/nas-webdav/文档/季度报告.docx', false, 482_113)
  add('/nas-webdav/文档/预算.xlsx', false, 91_240)
  add('/nas-webdav/文档/产品发布.pptx', false, 6_120_000)
  add('/nas-webdav/文档/合同.pdf', false, 1_204_000)
  add('/nas-webdav/文档/资料.zip', false, 73_400_320)
  add('/nas-webdav/文档/main.go', false, 0, 'package main\n\nfunc main() {}\n')
  add('/nas-webdav/文档/录音.m4a', false, 3_400_000)
  add('/nas-webdav/文档/演示.mp4', false, 54_000_000)
  add('/nas-webdav/文档/说明.txt', false, 0, '说明')
  add('/nas-webdav/文档/.DS_Store', false, 6148)
  for (let i = 1; i <= 30; i++) add(`/nas-webdav/照片/IMG_${String(1000 + i)}.jpg`, false, 2_000_000 + i * 1000)
  state.shares = seedShares()
  state.remotes = [{ id: 1, name: 'home-server', url: 'https://drive.example.com', username: 'admin', status: 'ok', is_admin: true, created: now(), last_seen: now() }]
  add('/home-server', true)
  add('/home-server/s3-backup', true)
  add('/home-server/s3-backup/db-2026-12-03.sql.gz', false, 52_428_800)
  state.jobs = [{ id: 1, name: '日志每日备份', kind: 'upload', src: '/var/log/app/*.log', dst: '/百度网盘/备份/日志', enabled: true, cron: '0 2 * * *', conflict: 'skip', include: [], exclude: [], last_run: new Date(Date.now() - 22 * 3600e3).toISOString(), last_state: 'done', next_run: new Date(Date.now() + 2 * 3600e3).toISOString() }]
  state.runs = [{ id: 1, job_id: 1, state: 'done', started: new Date(Date.now() - 22 * 3600e3).toISOString(), finished: new Date(Date.now() - 22 * 3600e3 + 95e3).toISOString(), files: 12, bytes: 34_000_000, failed: 0 }]
  state.mounts = [{ id: 1, source: '/oss-prod', mountpoint: '/Users/me/LemuniDrive/oss-prod', cache_mode: 'full', read_only: false, kind: 'nfs', status: 'mounted', cache_used: 734_003_200, pending_uploads: 0 }]
  state.tasks = [
    { id: 't-' + id(), spec: { kind: 'copy', src: '/nas-webdav/照片', dst: '/oss-prod/photos', conflict: 'skip' }, state: 'running', files_total: 30, files_done: 11, files_skipped: 0, files_failed: 0, bytes_total: 60_000_000, bytes_done: 22_000_000, speed: 3_200_000, created: now(), started: now(), user_id: 1, source: 'web' },
    { id: 't-' + id(), spec: { kind: 'fetch_url', src: 'https://example.com/file.iso', dst: '/oss-prod' }, state: 'failed', error: '下载失败：403 Forbidden', files_total: 1, files_done: 0, files_skipped: 0, files_failed: 1, bytes_total: 0, bytes_done: 0, speed: 0, created: now(), finished: now(), user_id: 1, source: 'mcp' },
  ]
  state.trash = [{ id: 'tr1', path: '/oss-prod/old-build.zip', is_dir: false, size: 9_000_000, deleted_by: 'admin', source: 'mcp', deleted_at: now(), expires_at: new Date(Date.now() + 30 * 864e5).toISOString() }]
  for (let i = 0; i < 30; i++) state.audit.push({ id: i + 1, time: new Date(Date.now() - i * 3600e3).toISOString(), user: 'admin', source: ['web', 'mcp', 'job', 'local'][i % 4], ip: '192.168.1.' + (i + 2), action: ['login', 'fs.write', 'fs.delete', 'storage.update'][i % 4], path: i % 4 ? '/oss-prod/releases/file' + i : '', size: i % 4 === 1 ? 1024 * i : 0, result: i % 7 === 0 ? 'error' : 'ok', token_id: i % 4 === 1 ? 1 : undefined, detail: '{"request_id":"' + id() + '"}' })
}
seed()
if (process.env.LEMUNI_MOCK_OWNER === '1') {
  state.needsSetup = false
  state.user = { id: 1, username: 'owner', display_name: '本机所有者', is_admin: true, totp_enabled: true, created: now() }
  state.users = [state.user]
  state.authState = 'ok'
}

// ---------------- 工具 ----------------
function send(res: ServerResponse, status: number, body?: unknown) {
  res.statusCode = status
  res.setHeader('Content-Type', 'application/json; charset=utf-8')
  res.end(body === undefined ? '' : JSON.stringify(body))
}
function fail(res: ServerResponse, status: number, code: string, message: string, detail?: Json) {
  send(res, status, { error: { code, message, detail } })
}
async function readBody(req: IncomingMessage): Promise<Buffer> {
  const chunks: Buffer[] = []
  for await (const c of req) chunks.push(c as Buffer)
  return Buffer.concat(chunks)
}
async function json(req: IncomingMessage): Promise<Json> {
  const b = await readBody(req)
  try {
    return b.length ? JSON.parse(b.toString('utf8')) : {}
  } catch {
    return {}
  }
}
function emit(type: string, data: unknown) {
  for (const c of state.sseClients) c.write(`event: ${type}\ndata: ${JSON.stringify(data)}\n\n`)
}
function norm(p: string) {
  const parts = (p || '/').split('/').filter(Boolean)
  return '/' + parts.join('/')
}
function parent(p: string) {
  const i = p.lastIndexOf('/')
  return i <= 0 ? '/' : p.slice(0, i)
}
function getNode(p: string) {
  return state.files.get(norm(p).toLowerCase())
}
function children(dir: string) {
  const d = norm(dir)
  const out: Node[] = []
  for (const n of state.files.values()) if (parent(n.path).toLowerCase() === d.toLowerCase() && n.path !== d) out.push(n)
  return out
}
function toEntry(n: Node) {
  const top = n.path.split('/')[1]
  const st = state.storages.find((s) => s.name === top)
  const remote = state.remotes.find((r) => r.name === top)
  const isRootChild = parent(n.path) === '/'
  return {
    path: n.path, name: n.name, is_dir: n.is_dir, size: n.size, mod_time: n.mod_time, mime: n.mime, storage: top, extra: n.extra,
    ...(isRootChild ? { kind: remote ? 'remote' : 'storage', driver: st?.driver || (remote ? 'lemuni' : undefined), status: st?.status || remote?.status || 'ok' } : {}),
    ...(remote && n.path.split('/').length === 3 && n.is_dir ? { kind: 'storage', driver: 's3', status: 'ok' } : {}),
  }
}
function putFile(p: string, data: Buffer, conflict = 'error'): Node | { error: string } {
  let path = norm(p)
  const existing = getNode(path)
  if (existing) {
    if (conflict === 'error') return { error: 'exists' }
    if (conflict === 'skip') return existing
    if (conflict === 'rename') {
      const dot = path.lastIndexOf('.')
      const base = dot > path.lastIndexOf('/') ? path.slice(0, dot) : path
      const ext = dot > path.lastIndexOf('/') ? path.slice(dot) : ''
      let i = 1
      while (getNode(`${base} (${i})${ext}`)) i++
      path = `${base} (${i})${ext}`
    }
  }
  mkdirp(parent(path))
  const n: Node = { path, name: path.split('/').pop()!, is_dir: false, size: data.length, mod_time: now(), data }
  state.files.set(path.toLowerCase(), n)
  emit('fs.changed', { dir: parent(path) })
  return n
}
function mkdirp(p: string) {
  const parts = norm(p).split('/').filter(Boolean)
  let cur = ''
  for (const x of parts) {
    cur += '/' + x
    if (!getNode(cur)) state.files.set(cur.toLowerCase(), { path: cur, name: x, is_dir: true, size: 0, mod_time: now() })
  }
}
function moveTree(src: string, dst: string, copy: boolean) {
  const s = norm(src)
  const d = norm(dst)
  const list = [...state.files.values()].filter((n) => n.path === s || n.path.startsWith(s + '/'))
  for (const n of list) {
    const np = d + n.path.slice(s.length)
    state.files.set(np.toLowerCase(), { ...n, path: np, name: np.split('/').pop()! })
    if (!copy) state.files.delete(n.path.toLowerCase())
  }
}
function page<T>(items: T[], q: URLSearchParams) {
  const limit = Math.min(1000, Number(q.get('limit')) || 100)
  const start = Number(q.get('cursor') || 0)
  return { items: items.slice(start, start + limit), next_cursor: start + limit < items.length ? String(start + limit) : undefined }
}
function storageView(s: Json) {
  return { ...s }
}
function totpOk(code: string) {
  return /^\d{6}$/.test(String(code || '').replace(/\s/g, ''))
}
function setCookie(res: ServerResponse) {
  res.setHeader('Set-Cookie', 'lemuni_session=mock; HttpOnly; SameSite=Strict; Path=/')
}
function info() {
  const owner = process.env.LEMUNI_MOCK_OWNER === '1'
  return { version: '0.1.0-mock', os: process.platform === 'win32' ? 'windows' : process.platform, arch: process.arch, needs_setup: owner ? false : state.needsSetup, local_owner: owner, user: state.user, auth_state: state.authState, csrf: state.csrf }
}
function audit(action: string, path = '') {
  state.audit.unshift({ id: state.audit.length + 1, time: now(), user: state.user?.username || '', source: 'web', ip: '127.0.0.1', action, path, result: 'ok' })
}

/** 分享转存任务完成时要放进目标目录的条目（任务 ID → 顶层条目），不随任务返回给界面。 */
const shareItems = new Map<string, { name: string; is_dir: boolean; size: number }[]>()

// 进行中的模拟任务每秒推进一次并推送事件（只在 dev server 启动后运行）
function tick() {
  for (const t of state.tasks) {
    if (t.state !== 'running') continue
    t.bytes_done = Math.min(t.bytes_total, t.bytes_done + t.speed)
    t.files_done = Math.min(t.files_total, Math.floor((t.bytes_done / Math.max(1, t.bytes_total)) * t.files_total))
    if (t.bytes_done >= t.bytes_total) {
      t.state = 'done'
      t.speed = 0
      t.finished = now()
      t.files_done = t.files_total
      // 分享转存：把转存的条目放进目标目录
      const items = shareItems.get(t.id)
      if (items && t.spec.dst) {
        shareItems.delete(t.id)
        mkdirp(t.spec.dst)
        for (const it of items) {
          const p = norm(t.spec.dst + '/' + it.name)
          if (getNode(p)) continue
          if (it.is_dir) mkdirp(p)
          else state.files.set(p.toLowerCase(), { path: p, name: it.name, is_dir: false, size: it.size, mod_time: now() })
        }
      }
      if (t.spec.dst) {
        mkdirp(t.spec.dst)
        emit('fs.changed', { dir: parent(t.spec.dst) })
      }
      emit('task.done', t)
    } else emit('task.progress', t)
  }
}

// ---------------- 路由 ----------------
async function handle(req: IncomingMessage, res: ServerResponse) {
  const url = new URL(req.url || '/', 'http://mock')
  const p = url.pathname.replace(/^\/api\/v1/, '')
  const q = url.searchParams
  const m = req.method || 'GET'

  // 管理远程服务器：模拟时直接转回本机数据
  const proxied = /^\/remotes\/\d+\/proxy(\/.*)$/.exec(p)
  if (proxied) {
    req.url = '/api/v1' + proxied[1] + url.search
    return handle(req, res)
  }

  if (m !== 'GET' && m !== 'HEAD' && p !== '/events' && req.headers['x-lemuni-csrf'] !== state.csrf && !['/setup', '/auth/login'].includes(p)) {
    return fail(res, 403, 'csrf_failed', 'CSRF 校验失败')
  }

  // ---- 系统与登录 ----
  if (p === '/info') return send(res, 200, info())
  if (p === '/setup' && m === 'POST') {
    const b = await json(req)
    if (!state.needsSetup) return fail(res, 409, 'conflict', '已经初始化过')
    if (b.token !== 'mock-setup-token') return fail(res, 403, 'setup_token_invalid', '初始化令牌不正确（模拟环境为 mock-setup-token）')
    if (!b.password || b.password.length < 10) return fail(res, 400, 'weak_password', '密码至少 10 位')
    state.needsSetup = false
    state.user = { id: 1, username: b.username, display_name: '', is_admin: true, totp_enabled: false, recovery_left: 10, can_add_storage: true, created: now(), last_login: now() }
    state.users = [state.user]
    state.authState = 'totp_setup_required'
    setCookie(res)
    return send(res, 200, { state: 'totp_setup_required', csrf: state.csrf })
  }
  if (p === '/auth/login' && m === 'POST') {
    const b = await json(req)
    const u = state.users.find((x) => x.username === b.username)
    if (!u || !b.password) return fail(res, 401, 'invalid_credentials', '用户名或密码错误')
    state.user = u
    state.authState = u.totp_enabled ? 'totp_required' : 'totp_setup_required'
    state.csrf = id()
    setCookie(res)
    audit('login')
    return send(res, 200, { state: state.authState, csrf: state.csrf })
  }
  if (p === '/auth/totp' && m === 'POST') {
    const b = await json(req)
    if (!(b.recovery_code && String(b.recovery_code).length >= 6) && !totpOk(b.code)) return fail(res, 401, 'totp_invalid', '验证码不正确')
    state.authState = 'ok'
    return send(res, 200, { state: 'ok', csrf: state.csrf })
  }
  if (p === '/auth/totp/setup' && m === 'POST') {
    const secret = 'JBSWY3DPEHPK3PXP'
    return send(res, 200, { secret, otpauth_uri: `otpauth://totp/LemuniDrive:${state.user?.username}?secret=${secret}&issuer=LemuniDrive&digits=6&period=30` })
  }
  if (p === '/auth/totp/confirm' && m === 'POST') {
    const b = await json(req)
    if (!totpOk(b.code)) return fail(res, 400, 'totp_invalid', '验证码不正确')
    if (state.user) state.user.totp_enabled = true
    state.authState = 'ok'
    return send(res, 200, { state: 'ok', recovery_codes: Array.from({ length: 10 }, () => randomBytes(5).toString('hex').replace(/(.{5})/, '$1-')) })
  }
  if (p === '/auth/reauth' && m === 'POST') return send(res, 200, { ok: true })
  if (p === '/auth/logout' && m === 'POST') {
    state.authState = ''
    state.user = null
    return send(res, 200, { ok: true })
  }
  if (p === '/events') {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' })
    res.write(': ok\n\n')
    state.sseClients.add(res)
    req.on('close', () => state.sseClients.delete(res))
    return
  }

  if (!state.user || state.authState !== 'ok') return fail(res, 401, 'unauthorized', '请先登录')

  // ---- 我的 ----
  if (p === '/me' && m === 'GET') return send(res, 200, state.user)
  if (p === '/me' && m === 'PATCH') {
    const b = await json(req)
    if (b.new_password && b.new_password.length < 10) return fail(res, 400, 'weak_password', '密码至少 10 位')
    if (b.display_name !== undefined) state.user.display_name = b.display_name
    return send(res, 200, state.user)
  }
  if (p === '/me/sessions') return send(res, 200, { items: [
    { id: 's1', kind: 'web', ip: '127.0.0.1', user_agent: req.headers['user-agent'], created: now(), last_seen: now(), current: true },
    { id: 's2', kind: 'device', client: 'LemuniDrive macOS', ip: '203.0.113.7', created: now(), last_seen: new Date(Date.now() - 3600e3).toISOString() },
  ] })
  if (p.startsWith('/me/sessions/') && m === 'DELETE') return send(res, 200, { ok: true })
  if (p === '/me/tokens' && m === 'GET') return send(res, 200, { items: state.tokens })
  if (p === '/me/tokens' && m === 'POST') {
    const b = await json(req)
    const token = 'lmd_' + randomBytes(32).toString('base64url')
    const item = { id: state.seq++, name: b.name, note: b.note, prefix: token.slice(0, 10), scope: b.scope, expires_at: b.expires_at, created: now(), last_used: null }
    state.tokens.push(item)
    return send(res, 200, { token, item })
  }
  if (p.startsWith('/me/tokens/') && m === 'DELETE') {
    state.tokens = state.tokens.filter((t) => String(t.id) !== p.split('/').pop())
    return send(res, 200, { ok: true })
  }

  // ---- 驱动与存储 ----
  if (p === '/drivers') return send(res, 200, { items: drivers })
  if (p === '/storages' && m === 'GET') return send(res, 200, { items: state.storages.map(storageView) })
  if (p === '/storages' && m === 'POST') {
    const b = await json(req)
    if (state.storages.some((s) => s.name.toLowerCase() === String(b.name).toLowerCase())) return fail(res, 409, 'exists', '名称已被使用')
    const d = drivers.find((x) => x.id === b.driver)
    if (!d) return fail(res, 400, 'invalid', '不认识的驱动')
    const config: Json = { ...b.config }
    for (const f of d.fields) if (f.secret && config[f.key]) config[f.key] = { set: true }
    if (b.auth_session) for (const f of d.fields) if (f.from_auth) config[f.key] = { set: true }
    const s = { id: state.seq++, name: b.name, driver: b.driver, config, owner_id: 1, read_only: !!b.read_only, hidden_from_ai: !!b.hidden_from_ai, disabled: false, status: 'ok', my_perm: 'manage', created: now(), updated: now() }
    state.storages.push(s)
    mkdirp('/' + s.name)
    audit('storage.add', '/' + s.name)
    return send(res, 200, s)
  }
  if (p === '/storages/login/start' && m === 'POST') return startLogin(res, 0, (await json(req)).driver)
  if (/^\/storages\/\d+\/login\/start$/.test(p)) return startLogin(res, Number(p.split('/')[2]), '')
  if (/^\/storages(\/\d+)?\/login\/poll$/.test(p)) {
    const b = await json(req)
    const s = state.logins.get(b.session)
    if (!s) return fail(res, 404, 'not_found', '授权会话不存在或已过期')
    const age = Date.now() - s.started
    if (age > 90_000) return send(res, 200, { step: { kind: 'expired' } })
    if (age > 9000) {
      if (s.storageId) {
        const st = state.storages.find((x) => x.id === s.storageId)
        if (st) {
          st.status = 'ok'
          delete st.status_message
          emit('storage.status', { name: st.name, status: 'ok' })
        }
      }
      return send(res, 200, { step: { kind: 'done', message: '登录成功', account: 'mock_user' } })
    }
    return send(res, 200, { step: { kind: 'qrcode', qr_content: 'https://example.com/qr/' + b.session, status: age > 5000 ? 'scanned' : 'waiting_scan', poll_after: 2_000_000_000, expires_at: new Date(s.started + 90_000).toISOString() } })
  }
  const sm = /^\/storages\/(\d+)(\/test)?$/.exec(p)
  if (sm) {
    const s = state.storages.find((x) => x.id === Number(sm[1]))
    if (!s) return fail(res, 404, 'not_found', '存储不存在')
    if (sm[2]) return s.status === 'auth_expired' ? fail(res, 401, 'auth_expired', '登录已失效，请重新登录') : send(res, 200, { ok: true, message: `「${s.name}」连接正常，延迟 38 ms` })
    if (m === 'GET') return send(res, 200, s)
    if (m === 'PATCH') {
      const b = await json(req)
      if (b.name && b.name !== s.name) {
        moveTree('/' + s.name, '/' + b.name, false)
        s.name = b.name
      }
      for (const k of ['read_only', 'hidden_from_ai', 'disabled']) if (b[k] !== undefined) s[k] = b[k]
      if (b.config) {
        const d = drivers.find((x) => x.id === s.driver)!
        for (const [k, v] of Object.entries(b.config)) s.config[k] = d.fields.find((f: Json) => f.key === k)?.secret ? { set: true } : v
      }
      s.updated = now()
      return send(res, 200, s)
    }
    if (m === 'DELETE') {
      state.storages = state.storages.filter((x) => x !== s)
      for (const k of [...state.files.keys()]) if (k === '/' + s.name.toLowerCase() || k.startsWith('/' + s.name.toLowerCase() + '/')) state.files.delete(k)
      return send(res, 200, { ok: true })
    }
  }

  // ---- 文件 ----
  if (p === '/fs/list') {
    const dir = norm(q.get('path') || '/')
    if (dir !== '/' && !getNode(dir)?.is_dir) return fail(res, 404, 'not_found', '目录不存在')
    if (dir === '/百度网盘') return fail(res, 401, 'auth_expired', '百度网盘登录已失效，请在存储管理里重新登录')
    if (dir === '/nas-webdav/照片') await new Promise((r) => setTimeout(r, 1500))
    return send(res, 200, page(children(dir).map(toEntry), q))
  }
  if (p === '/fs/stat') {
    const n = getNode(q.get('path') || '/')
    return n ? send(res, 200, { ...toEntry(n), hashes: n.is_dir ? undefined : { md5: 'd41d8cd98f00b204e9800998ecf8427e' } }) : fail(res, 404, 'not_found', '不存在')
  }
  if (p === '/fs/find') {
    const base = norm(q.get('path') || '/')
    const pat = (q.get('name') || '*').toLowerCase().replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.')
    const re = new RegExp('^' + pat + '$')
    const items = [...state.files.values()].filter((n) => (base === '/' || n.path.startsWith(base + '/')) && re.test(n.name.toLowerCase())).map(toEntry)
    return send(res, 200, page(items, q))
  }
  if (p === '/fs/content' && m === 'GET') {
    const n = getNode(q.get('path') || '')
    if (!n || n.is_dir) return fail(res, 404, 'not_found', '文件不存在')
    const data = n.data || Buffer.alloc(Math.min(n.size, 1024), 0x41)
    res.setHeader('Content-Type', n.mime || 'application/octet-stream')
    res.setHeader('Content-Security-Policy', 'sandbox')
    res.setHeader('X-Content-Type-Options', 'nosniff')
    if (q.get('download')) res.setHeader('Content-Disposition', `attachment; filename*=UTF-8''${encodeURIComponent(n.name)}`)
    const range = /bytes=(\d+)-(\d*)/.exec(String(req.headers.range || ''))
    if (range) {
      const start = Number(range[1])
      const end = Math.min(data.length - 1, range[2] ? Number(range[2]) : data.length - 1)
      res.statusCode = 206
      res.setHeader('Content-Range', `bytes ${start}-${end}/${data.length}`)
      return res.end(data.subarray(start, end + 1))
    }
    res.statusCode = 200
    return res.end(data)
  }
  if (p === '/fs/content' && m === 'PUT') {
    const data = await readBody(req)
    const r = putFile(q.get('path') || '', data, q.get('conflict') || 'error')
    if ('error' in r) return fail(res, 409, 'exists', '目标已存在')
    return send(res, 200, toEntry(r))
  }
  if (p === '/fs/mkdir' && m === 'POST') {
    const b = await json(req)
    if (getNode(b.path)) return fail(res, 409, 'exists', '已存在同名项目')
    mkdirp(b.path)
    emit('fs.changed', { dir: parent(norm(b.path)) })
    return send(res, 200, toEntry(getNode(b.path)!))
  }
  if (p === '/fs/rename' && m === 'POST') {
    const b = await json(req)
    const n = getNode(b.path)
    if (!n) return fail(res, 404, 'not_found', '不存在')
    const dst = (parent(n.path) === '/' ? '' : parent(n.path)) + '/' + b.new_name
    if (getNode(dst)) return fail(res, 409, 'exists', '已存在同名项目')
    moveTree(n.path, dst, false)
    return send(res, 200, toEntry(getNode(dst)!))
  }
  if ((p === '/fs/move' || p === '/fs/copy') && m === 'POST') {
    const b = await json(req)
    const n = getNode(b.src)
    if (!n) return fail(res, 404, 'not_found', '源不存在')
    let dst = norm(b.dst)
    if (getNode(dst)) {
      if (b.conflict === 'skip') return send(res, 200, { entry: toEntry(getNode(dst)!) })
      if (b.conflict === 'error') return fail(res, 409, 'exists', '目标已存在')
      if (b.conflict === 'rename') dst = dst + ' (1)'
    }
    const cross = n.path.split('/')[1] !== dst.split('/')[1]
    if (cross || n.is_dir) {
      const t = { id: 't-' + id(), spec: { kind: p === '/fs/copy' ? 'copy' : 'move', src: n.path, dst, conflict: b.conflict }, state: 'running', files_total: 3, files_done: 0, files_skipped: 0, files_failed: 0, bytes_total: 8_000_000, bytes_done: 0, speed: 2_000_000, created: now(), started: now(), user_id: 1, source: 'web' }
      moveTree(n.path, dst, p === '/fs/copy')
      state.tasks.unshift(t)
      return send(res, 200, { task: t })
    }
    moveTree(n.path, dst, p === '/fs/copy')
    return send(res, 200, { entry: toEntry(getNode(dst)!) })
  }
  if (p === '/fs/delete-info' && m === 'POST') {
    // 网盘类驱动有自带回收站；对象存储、WebDAV 等由 LemuniDrive 模拟（.lemuni-trash）
    const b = await json(req)
    const native = new Set(['baidu', 'quark', 'aliyundrive', '115', 'pikpak'])
    const days = state.settings.trash_retention_days
    const items = (b.paths as string[]).map((path) => {
      const drv = state.storages.find((s) => s.name === path.split('/')[1])?.driver || ''
      return { path, mode: days <= 0 ? 'off' : native.has(drv) ? 'native' : 'emulated', days, can_purge: true }
    })
    const modes = new Set(items.map((x) => x.mode))
    return send(res, 200, { mode: modes.size === 1 ? items[0].mode : 'mixed', days, can_purge: true, items })
  }
  if (p === '/fs/delete' && m === 'POST') {
    const b = await json(req)
    const n = getNode(b.path)
    if (!n) return fail(res, 404, 'not_found', '不存在')
    const top = n.path.split('/')[1]
    if (state.storages.find((s) => s.name === top)?.read_only) return fail(res, 403, 'forbidden', '存储为只读')
    if (!b.permanent) state.trash.unshift({ id: 'tr' + id(), path: n.path, is_dir: n.is_dir, size: n.size, deleted_by: state.user.username, source: 'web', deleted_at: now(), expires_at: new Date(Date.now() + 30 * 864e5).toISOString() })
    for (const k of [...state.files.keys()]) if (k === n.path.toLowerCase() || k.startsWith(n.path.toLowerCase() + '/')) state.files.delete(k)
    audit('fs.delete', n.path)
    return send(res, 200, { ok: true })
  }
  if (p === '/fs/link' && m === 'POST') {
    const b = await json(req)
    return send(res, 200, { url: `https://prod-releases.oss-cn-hangzhou.aliyuncs.com${encodeURI(b.path)}?Expires=${Math.floor(Date.now() / 1000) + b.expires_seconds}&Signature=mock`, expires: new Date(Date.now() + b.expires_seconds * 1000).toISOString() })
  }
  if (p === '/fs/hash') return send(res, 200, { algo: q.get('algo'), hash: randomBytes(q.get('algo') === 'md5' ? 16 : q.get('algo') === 'sha1' ? 20 : 32).toString('hex') })
  if (p === '/quota') return send(res, 200, { total: 2 * 1024 ** 4, used: Math.floor(Math.random() * 1.5 * 1024 ** 4), free: -1, trash: -1 })
  if (p === '/shares' && m === 'POST') {
    const b = await json(req)
    if (!String(b.paths?.[0] || '').startsWith('/百度网盘')) return fail(res, 400, 'not_supported', '该存储不支持原生分享')
    const top = String(b.paths[0]).split('/')[1]
    const sh: MockShare = { id: id(), url: 'https://pan.baidu.com/s/1mock' + id().slice(0, 6), password: b.password || 'ab12', paths: (b.paths as string[]).map((x) => x.slice(top.length + 1) || '/'),
      expires: b.expires_seconds ? new Date(Date.now() + b.expires_seconds * 1000).toISOString() : undefined, created: now(), storage: top }
    state.shares.unshift(sh)
    audit('share.create', b.paths[0])
    return send(res, 200, { ...sh, paths: b.paths })
  }
  if (p === '/shares' && m === 'GET') {
    const shareDrivers = new Set(drivers.filter((d) => (d.links || []).includes('share')).map((d) => d.id))
    return send(res, 200, listShares(state.shares, state.storages as { name: string; driver: string; status: string; disabled?: boolean }[], shareDrivers, q.get('storage') || undefined))
  }
  const shareDel = /^\/shares\/([^/]+)$/.exec(p)
  if (shareDel && m === 'DELETE') {
    const sid = decodeURIComponent(shareDel[1])
    const storage = q.get('storage') || ''
    const before = state.shares.length
    state.shares = state.shares.filter((x) => !(x.id === sid && (!storage || x.storage === storage)))
    if (state.shares.length === before) return fail(res, 404, 'not_found', '分享不存在')
    audit('share.cancel', storage)
    return send(res, 200, { ok: true })
  }

  // ---- 访问链接（mock/publicLinks.ts） ----
  if (p.startsWith('/fs/public-link') && m === 'POST') {
    const b = await json(req)
    const bucketRegion = (bucket: string) => getNode('/腾讯云/' + bucket)?.extra?.region as string | undefined
    const target = resolveLink(String(b.path || ''), bucketRegion)
    if (!target.ok) return fail(res, target.status, target.code, target.message)
    const n = getNode(b.path)
    if (!n) return fail(res, 404, 'not_found', '不存在')
    if (p === '/fs/public-link/info') return send(res, 200, target.body.info)
    if (b.expires_seconds < 0) return fail(res, 400, 'bad_request', 'expires_seconds 不能为负数')
    if (p === '/fs/public-link') {
      if (n.is_dir) return fail(res, 400, 'is_dir', '目录不能生成访问链接，请用导出')
      const r = makeLink(target.body, n.name, b)
      if (!r.ok) return fail(res, r.status, r.code, r.message)
      state.audit.unshift({ id: state.audit.length + 1, time: now(), user: state.user?.username || '', source: 'web', ip: '127.0.0.1', action: 'link.public', path: n.path, result: 'ok',
        detail: JSON.stringify({ domain: r.body.domain, signed: r.body.signed, expires_seconds: b.expires_seconds || 0 }) })
      return send(res, 200, r.body)
    }
    if (p === '/fs/public-link/export') {
      if (!n.is_dir) return fail(res, 400, 'bad_request', '只能导出目录')
      const format = b.format === 'csv' ? 'csv' : b.format === 'txt' || !b.format ? 'txt' : ''
      if (!format) return fail(res, 400, 'bad_request', 'format 只能是 txt 或 csv')
      const recursive = b.recursive !== false
      const limit = Math.min(100000, Number(b.limit) > 0 ? Number(b.limit) : 100000)
      const dir = n.path.toLowerCase()
      const files = [...state.files.values()]
        .filter((x) => !x.is_dir && x.path.toLowerCase().startsWith(dir + '/') && (recursive || parent(x.path).toLowerCase() === dir))
        .sort((a, c) => a.path.localeCompare(c.path))
        .map((x) => ({ path: x.path, name: x.name, size: x.size }))
      const out = exportText((path) => resolveLink(path, bucketRegion), files, format, b, limit)
      if (!out.ok) return fail(res, out.status, out.code, out.message)
      state.audit.unshift({ id: state.audit.length + 1, time: now(), user: state.user?.username || '', source: 'web', ip: '127.0.0.1', action: 'link.public_export', path: n.path, result: 'ok',
        detail: JSON.stringify({ count: out.body.count, signed: !!b.signed, expires_seconds: b.expires_seconds || 0 }) })
      res.statusCode = 200
      res.setHeader('Content-Type', format === 'csv' ? 'text/csv; charset=utf-8' : 'text/plain; charset=utf-8')
      res.setHeader('Content-Disposition', `attachment; filename*=utf-8''${encodeURIComponent(n.name + '-links.' + format)}`)
      res.setHeader('Cache-Control', 'no-store')
      res.setHeader('X-Lemuni-Count', String(out.body.count))
      if (out.body.truncated) res.setHeader('X-Lemuni-Truncated', 'true')
      return res.end(out.body.text)
    }
  }

  // ---- 打开别人的分享链接（mock/shares.ts） ----
  if (p.startsWith('/shares/') && m === 'POST') {
    const body = await json(req)
    const handled = await handleShares(p, m, body, {
      storages: () => state.storages,
      send: (b) => send(res, 200, b),
      fail: (status, code, message) => fail(res, status, code, message),
      createTask: ({ mock_items, ...x }) => {
        const t = { id: 't-' + id(), state: 'running', files_done: 0, files_skipped: 0, files_failed: 0, bytes_done: 0, created: now(), started: now(), user_id: 1, source: 'web', ...x }
        if (Array.isArray(mock_items)) shareItems.set(t.id, mock_items)
        state.tasks.unshift(t)
        audit('share.save', x.spec?.dst || '')
        return t
      },
    })
    if (handled) return
  }

  // ---- 断点续传上传 ----
  if (p === '/uploads' && m === 'POST') {
    const b = await json(req)
    const sid = id()
    state.uploads.set(sid, { path: b.path, size: b.size, offset: 0, chunks: [], conflict: b.conflict })
    return send(res, 200, { id: sid, path: b.path, size: b.size, offset: 0, part_size: 8 * 1024 * 1024 })
  }
  const um = /^\/uploads\/([0-9a-f]+)(\/complete)?$/.exec(p)
  if (um) {
    const u = state.uploads.get(um[1])
    if (!u) return fail(res, 404, 'not_found', '上传会话不存在或已过期')
    if (m === 'GET') return send(res, 200, { id: um[1], path: u.path, size: u.size, offset: u.offset })
    if (m === 'DELETE') {
      state.uploads.delete(um[1])
      return send(res, 200, { ok: true })
    }
    if (um[2] && m === 'POST') {
      if (u.offset !== u.size) return fail(res, 409, 'conflict', '数据不完整', { offset: u.offset })
      state.uploads.delete(um[1])
      const r = putFile(u.path, Buffer.concat(u.chunks), u.conflict)
      if ('error' in r) return fail(res, 409, 'exists', '目标已存在')
      return send(res, 200, toEntry(r))
    }
    if (m === 'PUT') {
      const off = Number(q.get('offset'))
      if (off !== u.offset) return fail(res, 409, 'offset_mismatch', '偏移不一致', { offset: u.offset })
      const data = await readBody(req)
      u.chunks.push(data)
      u.offset += data.length
      return send(res, 200, { offset: u.offset })
    }
  }

  // ---- 任务 / 回收站 ----
  if (p === '/tasks' && m === 'GET') return send(res, 200, page(state.tasks, q))
  if (p === '/tasks' && m === 'POST') {
    const b = await json(req)
    const t = { id: 't-' + id(), spec: b, state: 'running', files_total: 1, files_done: 0, files_skipped: 0, files_failed: 0, bytes_total: 20_000_000, bytes_done: 0, speed: 4_000_000, created: now(), started: now(), user_id: 1, source: 'web' }
    state.tasks.unshift(t)
    return send(res, 200, t)
  }
  const tm = /^\/tasks\/([^/]+)\/(cancel|retry)$/.exec(p)
  if (tm) {
    const t = state.tasks.find((x) => x.id === tm[1])
    if (!t) return fail(res, 404, 'not_found', '任务不存在')
    if (tm[2] === 'cancel') t.state = 'canceled'
    else Object.assign(t, { state: 'running', error: undefined, files_failed: 0, bytes_total: t.bytes_total || 10_000_000, bytes_done: 0, speed: 3_000_000 })
    return send(res, 200, t)
  }
  if (p === '/trash' && m === 'GET') return send(res, 200, page(state.trash.filter((x) => !q.get('storage') || x.path.split('/')[1] === q.get('storage')), q))
  const trm = /^\/trash\/([^/]+)(\/restore)?$/.exec(p)
  if (trm) {
    const t = state.trash.find((x) => x.id === trm[1])
    if (!t) return fail(res, 404, 'not_found', '回收站条目不存在')
    state.trash = state.trash.filter((x) => x !== t)
    if (trm[2]) {
      if (t.is_dir) mkdirp(t.path)
      else putFile(t.path, Buffer.from(''), 'rename')
    }
    return send(res, 200, { ok: true })
  }

  // ---- 定时任务 ----
  if (p === '/jobs' && m === 'GET') return send(res, 200, { items: state.jobs })
  if (p === '/jobs' && m === 'POST') {
    const b = await json(req)
    const j = { ...b, id: state.seq++, created: now(), next_run: new Date(Date.now() + 3600e3).toISOString() }
    state.jobs.push(j)
    return send(res, 200, j)
  }
  const jm = /^\/jobs\/(\d+)(\/run|\/runs)?$/.exec(p)
  if (jm) {
    const j = state.jobs.find((x) => x.id === Number(jm[1]))
    if (!j) return fail(res, 404, 'not_found', '定时任务不存在')
    if (jm[2] === '/runs') return send(res, 200, page(state.runs.filter((r) => r.job_id === j.id), q))
    if (jm[2] === '/run') {
      const r = { id: state.seq++, job_id: j.id, state: 'done', started: now(), finished: new Date(Date.now() + 4000).toISOString(), files: 3, bytes: 1_200_000, failed: 1, failures: [{ path: '/var/log/app/locked.log', error: '文件被占用' }] }
      state.runs.unshift(r)
      Object.assign(j, { last_run: now(), last_state: 'done' })
      return send(res, 200, r)
    }
    if (m === 'PATCH') return send(res, 200, Object.assign(j, await json(req)))
    if (m === 'DELETE') {
      state.jobs = state.jobs.filter((x) => x !== j)
      return send(res, 200, { ok: true })
    }
  }

  // ---- 挂载 / 远程 / 服务 / 设置 / 升级 ----
  if (p === '/mounts' && m === 'GET') return send(res, 200, { items: state.mounts })
  if (p === '/mounts' && m === 'POST') {
    const b = await json(req)
    const mt = { id: state.seq++, source: b.source, mountpoint: b.mountpoint || `/Users/me/LemuniDrive/${b.source.split('/').filter(Boolean).pop() || 'all'}`, cache_mode: b.cache_mode, read_only: b.read_only, kind: 'nfs', status: 'mounting', cache_used: 0 }
    state.mounts.push(mt)
    setTimeout(() => {
      mt.status = 'mounted'
      emit('mount.status', mt)
    }, 1500)
    return send(res, 200, mt)
  }
  const mm = /^\/mounts\/(\d+)(\/free|\/pin)?$/.exec(p)
  if (mm) {
    const mt = state.mounts.find((x) => x.id === Number(mm[1]))
    if (!mt) return fail(res, 404, 'not_found', '挂载不存在')
    if (mm[2] === '/free') mt.cache_used = 0
    else if (!mm[2] && m === 'DELETE') state.mounts = state.mounts.filter((x) => x !== mt)
    return send(res, 200, { ok: true })
  }
  if (p === '/remotes' && m === 'GET') return send(res, 200, { items: state.remotes })
  if (p === '/remotes' && m === 'POST') {
    const b = await json(req)
    if (!totpOk(b.code)) return fail(res, 401, 'totp_invalid', '两步验证码不正确')
    const r = { id: state.seq++, name: b.name, url: b.url, username: b.username, status: 'ok', is_admin: false, created: now(), last_seen: now() }
    state.remotes.push(r)
    mkdirp('/' + b.name)
    mkdirp('/' + b.name + '/shared')
    return send(res, 200, r)
  }
  const rm = /^\/remotes\/(\d+)(\/login)?$/.exec(p)
  if (rm) {
    const r = state.remotes.find((x) => x.id === Number(rm[1]))
    if (!r) return fail(res, 404, 'not_found', '服务器不存在')
    if (rm[2]) return send(res, 200, Object.assign(r, { status: 'ok' }))
    state.remotes = state.remotes.filter((x) => x !== r)
    return send(res, 200, { ok: true })
  }
  if (p === '/server' && m === 'GET') return send(res, 200, state.server)
  if (p === '/server' && m === 'PATCH') {
    Object.assign(state.server, await json(req))
    state.server.running = state.server.enabled
    return send(res, 200, state.server)
  }
  if (p === '/settings' && m === 'GET') return send(res, 200, state.settings)
  if (p === '/settings' && m === 'PATCH') return send(res, 200, Object.assign(state.settings, await json(req)))
  if (p === '/update' && m === 'GET') return send(res, 200, { current: '0.1.0-mock', latest: '0.2.0', available: true, notes: '- 新增 SMB 驱动\n- 修复挂载缓存淘汰问题', published_at: now(), checked_at: now() })
  if (p === '/update' && m === 'POST') return send(res, 200, { current: '0.1.0-mock', latest: '0.2.0', available: true, notes: '- 新增 SMB 驱动', checked_at: now() })
  if (p === '/update/apply') return send(res, 200, { current: '0.1.0-mock', latest: '0.2.0', available: true, applying: true })

  // ---- 账号 / 审计 ----
  if (p === '/admin/users' && m === 'GET') return send(res, 200, { items: state.users })
  if (p === '/admin/users' && m === 'POST') {
    const b = await json(req)
    if (state.users.some((u) => u.username === b.username)) return fail(res, 409, 'exists', '用户名已存在')
    const u = { id: state.seq++, username: b.username, display_name: b.display_name, is_admin: !!b.is_admin, can_add_storage: b.can_add_storage !== false, totp_enabled: false, created: now(), last_login: null, grants: [] }
    state.users.push(u)
    return send(res, 200, u)
  }
  const am = /^\/admin\/users\/(\d+)(\/grants)?$/.exec(p)
  if (am) {
    const u = state.users.find((x) => x.id === Number(am[1]))
    if (!u) return fail(res, 404, 'not_found', '账号不存在')
    if (am[2] && m === 'GET') return send(res, 200, { items: u.grants || [] })
    if (am[2] && m === 'PUT') {
      u.grants = (await json(req)).items
      return send(res, 200, { ok: true })
    }
    if (m === 'PATCH') {
      const b = await json(req)
      for (const k of ['display_name', 'is_admin', 'can_add_storage', 'disabled']) if (b[k] !== undefined) u[k] = b[k]
      if (b.reset_totp) u.totp_enabled = false
      if (b.unlock) u.locked_until = null
      return send(res, 200, u)
    }
    if (m === 'DELETE') {
      state.users = state.users.filter((x) => x !== u)
      return send(res, 200, { ok: true })
    }
  }
  if (p === '/admin/audit') {
    const kw = (q.get('q') || '').toLowerCase()
    return send(res, 200, page(state.audit.filter((a) => (!kw || JSON.stringify(a).toLowerCase().includes(kw)) && (!q.get('source') || a.source === q.get('source')) && (!q.get('result') || a.result === q.get('result'))), q))
  }
  if (p === '/admin/audit/export.csv') {
    res.setHeader('Content-Type', 'text/csv; charset=utf-8')
    res.setHeader('Content-Disposition', 'attachment; filename="audit.csv"')
    return res.end('time,user,action,path,result\n' + state.audit.map((a) => [a.time, a.user, a.action, a.path, a.result].join(',')).join('\n'))
  }

  return fail(res, 404, 'not_found', `模拟接口未实现：${m} ${p}`)
}

function startLogin(res: ServerResponse, storageId: number, driver: string) {
  const session = id()
  state.logins.set(session, { started: Date.now(), storageId, driver })
  return send(res, 200, { session, step: { kind: 'qrcode', qr_content: 'https://example.com/qr/' + session, status: 'waiting_scan', poll_after: 2_000_000_000, expires_at: new Date(Date.now() + 90_000).toISOString(), message: '模拟：9 秒后自动登录成功' } })
}

export function mockApi(): Plugin {
  return {
    name: 'lemuni-drive-mock-api',
    apply: 'serve',
    configureServer(server) {
      setInterval(tick, 1000).unref()
      server.middlewares.use((req, res, next) => {
        if (!req.url?.startsWith('/api/v1/')) return next()
        handle(req, res).catch((e) => fail(res, 500, 'internal', String(e?.message || e)))
      })
      server.config.logger.info('\n  LemuniDrive 模拟接口已启用：初始化令牌 mock-setup-token，两步验证码任意 6 位数字\n')
    },
  }
}
