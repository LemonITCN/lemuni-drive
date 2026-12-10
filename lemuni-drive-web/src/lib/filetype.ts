// 按扩展名 / MIME 判断预览方式与图标。
import type { Entry } from '@/api/types'
import { extOf } from './path'

export type PreviewKind = 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | 'code' | 'text' | 'none'

const IMAGE = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'ico', 'avif', 'svg']
const VIDEO = ['mp4', 'webm', 'm4v', 'mov', 'ogv', 'mkv', 'avi', 'wmv', 'flv', 'f4v', 'rmvb', 'rm', '3gp', 'mpg', 'mpeg', 'm2ts', 'mts', 'vob', 'asf']
const AUDIO = ['mp3', 'wav', 'ogg', 'oga', 'm4a', 'aac', 'flac', 'opus', 'wma', 'ape', 'amr', 'aiff', 'aif', 'mka']
const MARKDOWN = ['md', 'markdown', 'mdown', 'mkd']
const CODE = [
  'js', 'mjs', 'cjs', 'ts', 'tsx', 'jsx', 'vue', 'go', 'rs', 'py', 'rb', 'java', 'kt', 'kts', 'swift', 'c', 'h', 'cc', 'cpp', 'hpp', 'cs',
  'php', 'sh', 'bash', 'zsh', 'ps1', 'bat', 'cmd', 'sql', 'json', 'jsonc', 'yaml', 'yml', 'toml', 'ini', 'conf', 'xml', 'html', 'htm', 'css',
  'scss', 'less', 'dart', 'lua', 'r', 'scala', 'gradle', 'proto', 'graphql', 'dockerfile', 'makefile', 'ets', 'arkts', 'm', 'mm', 'pl',
]
const TEXT = ['txt', 'log', 'csv', 'tsv', 'env', 'gitignore', 'properties', 'srt', 'vtt', 'rst', 'adoc', 'license', 'readme', 'cfg', 'lock']
const ARCHIVE = ['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'zst', 'dmg', 'iso', 'apk', 'ipa', 'hap', 'exe', 'msi', 'deb', 'rpm', 'appimage']
const DOC = ['doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'pages', 'numbers', 'key', 'odt', 'ods', 'odp', 'rtf']

export function previewKind(e: Pick<Entry, 'name' | 'mime' | 'is_dir'>): PreviewKind {
  if (e.is_dir) return 'none'
  const ext = extOf(e.name)
  const mime = (e.mime || '').toLowerCase()
  const lower = e.name.toLowerCase()
  if (IMAGE.includes(ext) || mime.startsWith('image/')) return 'image'
  if (VIDEO.includes(ext) || mime.startsWith('video/')) return 'video'
  if (AUDIO.includes(ext) || mime.startsWith('audio/')) return 'audio'
  if (ext === 'pdf' || mime === 'application/pdf') return 'pdf'
  if (MARKDOWN.includes(ext)) return 'markdown'
  if (CODE.includes(ext) || lower === 'dockerfile' || lower === 'makefile') return 'code'
  if (TEXT.includes(ext) || mime.startsWith('text/') || !ext) return 'text'
  return 'none'
}

/** 音视频文件：打开时进在线播放（§15.6）。 */
export function isMedia(e: Pick<Entry, 'name' | 'mime' | 'is_dir'>): boolean {
  const k = previewKind(e)
  return k === 'video' || k === 'audio'
}

/** 文件图标名（components/icons）。 */
export function fileIcon(e: Pick<Entry, 'name' | 'mime' | 'is_dir' | 'kind'>): string {
  if (e.kind === 'remote') return 'server'
  if (e.kind === 'storage') return 'drive'
  if (e.is_dir) return 'folder'
  const ext = extOf(e.name)
  switch (previewKind(e)) {
    case 'image': return 'image'
    case 'video': return 'video'
    case 'audio': return 'audio'
    case 'pdf': return 'file-pdf'
    case 'markdown': return 'markdown'
    case 'code': return 'code'
    case 'text': return 'page'
  }
  if (ARCHIVE.includes(ext)) return 'archive'
  if (DOC.includes(ext)) return 'page'
  return 'file'
}

/** 文本类预览最多读取的字节数。 */
export const TEXT_PREVIEW_LIMIT = 1024 * 1024

// ---- 卡片视图的文件标签（docs/design.md §3）：按类型着色，PDF 红、文档蓝、表格绿、压缩包琥珀、代码灰紫…… ----
export type FileCategory = 'folder' | 'bucket' | 'pdf' | 'doc' | 'sheet' | 'slide' | 'archive' | 'code' | 'image' | 'video' | 'audio' | 'text' | 'other'

const WORD = ['doc', 'docx', 'pages', 'odt', 'rtf', 'wps']
const SHEET = ['xls', 'xlsx', 'numbers', 'ods', 'csv', 'tsv', 'et']
const SLIDE = ['ppt', 'pptx', 'key', 'odp', 'dps']

export function fileCategory(e: Pick<Entry, 'name' | 'mime' | 'is_dir'>, bucket = false): FileCategory {
  if (e.is_dir) return bucket ? 'bucket' : 'folder'
  const ext = extOf(e.name)
  if (WORD.includes(ext)) return 'doc'
  if (SHEET.includes(ext)) return 'sheet'
  if (SLIDE.includes(ext)) return 'slide'
  if (ARCHIVE.includes(ext)) return 'archive'
  switch (previewKind(e)) {
    case 'image': return 'image'
    case 'video': return 'video'
    case 'audio': return 'audio'
    case 'pdf': return 'pdf'
    case 'code': return 'code'
    case 'markdown':
    case 'text': return 'text'
  }
  return 'other'
}

/** 文件标签上的短文字：扩展名大写，最多 4 个字符；没有扩展名时为空。 */
export function fileTagLabel(name: string): string {
  return extOf(name).toUpperCase().slice(0, 4)
}

/** 卡片能否显示真实缩略图：图片且不太大（没有缩略图接口，直接取文件内容，避免拉大文件）。 */
export const THUMB_MAX_BYTES = 12 * 1024 * 1024
export function hasThumb(e: Pick<Entry, 'name' | 'mime' | 'is_dir' | 'size'>): boolean {
  return !e.is_dir && previewKind(e) === 'image' && (e.size || 0) <= THUMB_MAX_BYTES
}
