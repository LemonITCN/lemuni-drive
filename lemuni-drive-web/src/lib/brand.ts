// 侧栏存储卡片的品牌色方块（docs/design.md §2）：两字以内缩写 + 驱动品牌色；不认识的驱动按名字取稳定的颜色。

const DRIVER_COLORS: Record<string, string> = {
  baidu: '#2468F2',
  aliyundrive: '#FF6A00',
  oss: '#FF6A00',
  oss_account: '#FF6A00',
  cos: '#006EFF',
  cos_account: '#006EFF',
  s3: '#E7731C',
  s3_account: '#E7731C',
  r2: '#F38020',
  onedrive: '#0F6CBD',
  googledrive: '#1A73E8',
  dropbox: '#0061FE',
  quark: '#3B6CF6',
  '115': '#2777F8',
  cloud115: '#2777F8',
  '123pan': '#597DFC',
  pan123: '#597DFC',
  uc: '#F2730C',
  tianyi: '#1E88E5',
  xunlei: '#2C7DF6',
  thunder: '#2C7DF6',
  lanzou: '#3AA0E8',
  pikpak: '#306EFF',
  weiyun: '#2E7BF6',
  mcloud: '#0091FF',
  webdav: '#5C685F',
  sftp: '#3F4A5A',
  ftp: '#556270',
  smb: '#4A5A6A',
  local: '#6B7770',
  lemuni: '#2F9E57',
}

const PALETTE = ['#2F9E57', '#2F6FDE', '#6A55D8', '#D9603A', '#2B8F8A', '#C2477E', '#C28A12', '#4F5A53']

function hash(s: string): number {
  let h = 0
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0
  return h
}

export function brandColor(driver: string | undefined, name: string): string {
  if (driver && DRIVER_COLORS[driver]) return DRIVER_COLORS[driver]
  return PALETTE[hash(name) % PALETTE.length]
}

/** 两字以内的缩写：中文取前两个字；英文多个单词取首字母，单个单词取前两个字母。 */
export function abbrev(name: string): string {
  const s = name.trim()
  if (!s) return '?'
  const chars = Array.from(s)
  if (/[㐀-鿿豈-﫿]/.test(chars[0])) return chars.slice(0, 2).join('')
  const words = s.split(/[\s\-_.]+/).filter(Boolean)
  if (words.length >= 2) return (Array.from(words[0])[0] + Array.from(words[1])[0]).toUpperCase()
  const w = Array.from(words[0] || s)
  return (w[0].toUpperCase() + (w[1] || '').toLowerCase())
}
