import { isZh, t } from './I18n';
import { Entry } from './Types';
import { Icons } from '../theme/Icons';

// 数字、时间、路径、文件类型的显示与判断（同 Web 的 lib/format.ts、lib/path.ts、lib/filetype.ts）。

const UNITS: string[] = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];

export function formatSize(n: number | undefined | null): string {
  if (n === undefined || n === null || n < 0 || !Number.isFinite(n)) {
    return '—';
  }
  if (n < 1024) {
    return n + ' B';
  }
  let i = 0;
  let v = n;
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024;
    i++;
  }
  return (v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)) + ' ' + UNITS[i];
}

export function formatSpeed(n: number | undefined | null): string {
  if (n === undefined || n === null || n <= 0) {
    return '';
  }
  return formatSize(n) + '/s';
}

function pad(n: number): string {
  return n < 10 ? '0' + n : String(n);
}

function parseTime(s: string | undefined | null): Date | null {
  if (s === undefined || s === null || s.length === 0 || s.startsWith('0001-')) {
    return null;
  }
  const d = new Date(s);
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 1980) {
    return null;
  }
  return d;
}

/** 列表里的时间：今天只显示时分，今年显示月日时分，其余带年份。 */
export function formatTime(s: string | undefined | null): string {
  const d = parseTime(s);
  if (d === null) {
    return '—';
  }
  const now = new Date();
  const hm = pad(d.getHours()) + ':' + pad(d.getMinutes());
  if (d.toDateString() === now.toDateString()) {
    return hm;
  }
  const md = isZh() ? (d.getMonth() + 1) + '月' + d.getDate() + '日' : pad(d.getMonth() + 1) + '-' + pad(d.getDate());
  if (d.getFullYear() === now.getFullYear()) {
    return md + ' ' + hm;
  }
  return d.getFullYear() + (isZh() ? '年' : '-') + md + ' ' + hm;
}

export function formatFullTime(s: string | undefined | null): string {
  const d = parseTime(s);
  if (d === null) {
    return '—';
  }
  return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' +
    pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds());
}

/** 精确到分钟的完整时间（2026-12-14 15:40）。 */
export function formatMinuteTime(s: string | undefined | null): string {
  const d = parseTime(s);
  if (d === null) {
    return '—';
  }
  return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
}

export function timeValue(s: string | undefined | null): number {
  const d = parseTime(s);
  return d === null ? 0 : d.getTime();
}

export function percent(done: number | undefined, total: number | undefined): number {
  if (done === undefined || total === undefined || total <= 0) {
    return 0;
  }
  return Math.max(0, Math.min(100, Math.round(done / total * 100)));
}

/** 剩余时间（秒）显示。 */
export function formatEta(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return '';
  }
  if (seconds < 60) {
    return t('fmt.seconds', Math.ceil(seconds));
  }
  if (seconds < 3600) {
    return t('fmt.minutes', Math.ceil(seconds / 60));
  }
  return t('fmt.hours', (seconds / 3600).toFixed(1));
}

/**
 * 交互授权的轮询间隔（vfs.AuthStep.PollAfter，Go 的 time.Duration 是纳秒；兼容秒与毫秒），夹在 1~10 秒。
 */
export function pollDelayMs(v: number | undefined): number {
  let ms = 2000;
  if (v !== undefined && v > 0) {
    if (v >= 1e6) {
      ms = v / 1e6;
    } else if (v >= 100) {
      ms = v;
    } else {
      ms = v * 1000;
    }
  }
  return Math.max(1000, Math.min(10000, ms));
}

// ---------------- 路径（统一命名空间，§7） ----------------

export function joinPath(dir: string, name: string): string {
  if (dir === '/' || dir.length === 0) {
    return '/' + name;
  }
  return (dir.endsWith('/') ? dir : dir + '/') + name;
}

export function parentPath(p: string): string {
  if (p === '/' || p.length === 0) {
    return '/';
  }
  const s = p.endsWith('/') ? p.substring(0, p.length - 1) : p;
  const i = s.lastIndexOf('/');
  return i <= 0 ? '/' : s.substring(0, i);
}

export function baseName(p: string): string {
  const s = p.endsWith('/') && p.length > 1 ? p.substring(0, p.length - 1) : p;
  const i = s.lastIndexOf('/');
  return i < 0 ? s : s.substring(i + 1);
}

/** 路径的每一级：[{name, path}]，第一项是根。 */
export class Crumb {
  name: string = '';
  path: string = '/';

  constructor(name: string, path: string) {
    this.name = name;
    this.path = path;
  }
}

export function crumbs(p: string): Crumb[] {
  const out: Crumb[] = [new Crumb('', '/')];
  const parts = p.split('/').filter((x: string) => x.length > 0);
  let cur = '';
  for (let i = 0; i < parts.length; i++) {
    cur += '/' + parts[i];
    out.push(new Crumb(parts[i], cur));
  }
  return out;
}

/** 路径是否在 dir 之内（含 dir 本身）。 */
export function within(p: string, dir: string): boolean {
  if (dir === '/') {
    return true;
  }
  return p === dir || p.startsWith(dir + '/');
}

export function extOf(name: string): string {
  const i = name.lastIndexOf('.');
  if (i <= 0 || i === name.length - 1) {
    return '';
  }
  return name.substring(i + 1).toLowerCase();
}

/** 存储名规则（§7）：字母数字、汉字、_ . -，1~64 个字符。 */
export function validStorageName(name: string): boolean {
  if (name === '.' || name === '..') {
    return false;
  }
  return /^[A-Za-z0-9㐀-鿿_.-]{1,64}$/.test(name);
}

/** 文件名是否可用（不含 / 与控制字符，不是 . 或 ..）。 */
export function validFileName(name: string): boolean {
  if (name.length === 0 || name === '.' || name === '..' || name.length > 255) {
    return false;
  }
  return !/[\/\\\u0000-\u001f]/.test(name);
}

// ---------------- 文件类型 ----------------

const IMAGE: string[] = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'ico', 'avif', 'heic', 'heif'];
const VIDEO: string[] = ['mp4', 'webm', 'm4v', 'mov', 'mkv', '3gp', 'ts'];
const AUDIO: string[] = ['mp3', 'wav', 'ogg', 'oga', 'm4a', 'aac', 'flac', 'opus', 'amr'];
const MARKDOWN: string[] = ['md', 'markdown', 'mdown', 'mkd'];
const CODE: string[] = [
  'js', 'mjs', 'cjs', 'ts', 'tsx', 'jsx', 'vue', 'go', 'rs', 'py', 'rb', 'java', 'kt', 'kts', 'swift', 'c', 'h', 'cc', 'cpp', 'hpp',
  'cs', 'php', 'sh', 'bash', 'zsh', 'ps1', 'bat', 'cmd', 'sql', 'json', 'jsonc', 'json5', 'yaml', 'yml', 'toml', 'ini', 'conf', 'xml',
  'html', 'htm', 'css', 'scss', 'less', 'dart', 'lua', 'r', 'scala', 'gradle', 'proto', 'graphql', 'ets', 'm', 'mm', 'pl', 'svg',
];
const TEXT: string[] = ['txt', 'log', 'csv', 'tsv', 'env', 'gitignore', 'properties', 'srt', 'vtt', 'rst', 'adoc', 'cfg', 'lock'];
const ARCHIVE: string[] = ['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'zst', 'dmg', 'iso', 'apk', 'ipa', 'hap', 'app', 'exe',
  'msi', 'deb', 'rpm', 'appimage'];
const DOC: string[] = ['doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'pages', 'numbers', 'key', 'odt', 'ods', 'odp', 'rtf', 'pdf'];

/** 预览方式：image / video / audio / text（含 Markdown 与代码）/ system（交给系统预览）/ none。 */
export function previewKind(e: Entry): string {
  if (e.is_dir) {
    return 'none';
  }
  const ext = extOf(e.name);
  const mime = (e.mime ?? '').toLowerCase();
  if (IMAGE.includes(ext) || (mime.startsWith('image/') && mime !== 'image/svg+xml')) {
    return 'image';
  }
  if (VIDEO.includes(ext) || mime.startsWith('video/')) {
    return 'video';
  }
  if (AUDIO.includes(ext) || mime.startsWith('audio/')) {
    return 'audio';
  }
  if (MARKDOWN.includes(ext) || CODE.includes(ext) || TEXT.includes(ext) || mime.startsWith('text/') || ext.length === 0) {
    return 'text';
  }
  if (DOC.includes(ext)) {
    return 'system';
  }
  return 'none';
}

export function fileIcon(e: Entry): string {
  if (e.kind === 'remote') {
    return Icons.server;
  }
  if (e.kind === 'storage') {
    return Icons.drive;
  }
  if (e.is_dir) {
    return Icons.folder;
  }
  const ext = extOf(e.name);
  const k = previewKind(e);
  if (k === 'image') {
    return Icons.image;
  }
  if (k === 'video') {
    return Icons.video;
  }
  if (k === 'audio') {
    return Icons.audio;
  }
  if (ext === 'pdf') {
    return Icons.filePdf;
  }
  if (MARKDOWN.includes(ext)) {
    return Icons.markdown;
  }
  if (CODE.includes(ext)) {
    return Icons.code;
  }
  if (ARCHIVE.includes(ext)) {
    return Icons.archive;
  }
  if (k === 'text' || DOC.includes(ext)) {
    return Icons.page;
  }
  return Icons.file;
}

/** 常见扩展名的 MIME（给系统预览与分享用）。 */
export function mimeOf(name: string, fallback: string | undefined): string {
  if (fallback !== undefined && fallback.length > 0) {
    return fallback;
  }
  const ext = extOf(name);
  const m: Record<string, string> = {
    'pdf': 'application/pdf', 'png': 'image/png', 'jpg': 'image/jpeg', 'jpeg': 'image/jpeg', 'gif': 'image/gif',
    'webp': 'image/webp', 'mp4': 'video/mp4', 'mov': 'video/quicktime', 'mp3': 'audio/mpeg', 'm4a': 'audio/mp4',
    'txt': 'text/plain', 'md': 'text/markdown', 'json': 'application/json', 'zip': 'application/zip',
    'doc': 'application/msword', 'docx': 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    'xls': 'application/vnd.ms-excel', 'xlsx': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    'ppt': 'application/vnd.ms-powerpoint', 'pptx': 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
  };
  return m[ext] ?? 'application/octet-stream';
}
