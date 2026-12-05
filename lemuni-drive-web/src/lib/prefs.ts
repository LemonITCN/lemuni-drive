// 用户自定义外观（docs/design.md §5）：强调色、密度、默认视图与卡片大小、隐藏文件与扩展名。
// 只存本浏览器（localStorage），读写失败时用默认值照常工作。主题（浅色 / 深色）仍在 lib/theme.ts。
import { reactive, watch } from 'vue'
import { readJSON, writeJSON } from './localStore'

export type Accent = 'lemon' | 'sea' | 'indigo' | 'coral' | 'graphite' | 'system'
export type Density = 'comfortable' | 'compact'
export type ViewMode = 'card' | 'list'

export const ACCENTS: { id: Exclude<Accent, 'system'>; light: string; dark: string }[] = [
  { id: 'lemon', light: '#2F9E57', dark: '#4CC277' },
  { id: 'sea', light: '#2F6FDE', dark: '#5C93F0' },
  { id: 'indigo', light: '#6A55D8', dark: '#9585F0' },
  { id: 'coral', light: '#D9603A', dark: '#EE8460' },
  { id: 'graphite', light: '#4F5A53', dark: '#A3ADA6' },
]

/** 卡片大小（卡片宽度，像素）：96–240 连续可调。 */
export const CARD_MIN = 96
export const CARD_MAX = 240
export const CARD_DEFAULT = 148
export const CARD_STEP = 16

export function clampCard(n: unknown): number {
  const v = Math.round(Number(n))
  if (n === null || n === '' || !Number.isFinite(v)) return CARD_DEFAULT
  return Math.min(CARD_MAX, Math.max(CARD_MIN, v))
}

export interface Prefs {
  accent: Accent
  density: Density
  defaultView: ViewMode
  defaultCardSize: number
  showHidden: boolean
  showExt: boolean
}

export const DEFAULT_PREFS: Prefs = {
  accent: 'lemon',
  density: 'comfortable',
  defaultView: 'card',
  defaultCardSize: CARD_DEFAULT,
  showHidden: false,
  showExt: true,
}

const KEY = 'ld.prefs.v1'
const ACCENT_IDS: Accent[] = ['lemon', 'sea', 'indigo', 'coral', 'graphite', 'system']

/** 规整从存储读回的值：未知字段丢掉，非法值回到默认。 */
export function sanitizePrefs(raw: unknown): Prefs {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  return {
    accent: ACCENT_IDS.includes(r.accent as Accent) ? (r.accent as Accent) : DEFAULT_PREFS.accent,
    density: r.density === 'compact' ? 'compact' : 'comfortable',
    defaultView: r.defaultView === 'list' ? 'list' : 'card',
    defaultCardSize: r.defaultCardSize === undefined ? CARD_DEFAULT : clampCard(r.defaultCardSize),
    showHidden: r.showHidden === true,
    showExt: r.showExt !== false,
  }
}

export const prefs = reactive<Prefs>(sanitizePrefs(readJSON(KEY, {})))

/** 浏览器是否支持系统强调色（CSS AccentColor）。 */
export function systemAccentSupported(): boolean {
  try {
    return typeof CSS !== 'undefined' && !!CSS.supports?.('color', 'AccentColor')
  } catch {
    return false
  }
}

function apply() {
  if (typeof document === 'undefined') return
  const el = document.documentElement
  el.dataset.accent = prefs.accent === 'system' && !systemAccentSupported() ? 'lemon' : prefs.accent
  el.dataset.density = prefs.density
}

let started = false
export function initPrefs() {
  apply()
  if (started) return
  started = true
  watch(prefs, () => {
    writeJSON(KEY, { ...prefs })
    apply()
  }, { deep: true })
}

export function resetPrefs() {
  Object.assign(prefs, DEFAULT_PREFS)
}

/** 是否显示该条目（隐藏文件：名字以 . 开头）。 */
export function visibleByPrefs(name: string, showHidden = prefs.showHidden): boolean {
  return showHidden || !name.startsWith('.')
}

/** 按「显示扩展名」偏好得到显示名：关闭时去掉最后一个扩展名（文件夹、隐藏文件、无扩展名的保持原样）。 */
export function displayName(name: string, isDir: boolean, showExt = prefs.showExt): string {
  if (showExt || isDir) return name
  const i = name.lastIndexOf('.')
  return i > 0 ? name.slice(0, i) : name
}
