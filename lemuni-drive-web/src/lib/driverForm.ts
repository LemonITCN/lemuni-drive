// 驱动配置表单（vfs.DriverInfo.Fields）的纯逻辑：显示条件、初始值、校验、提交内容。
// 界面不写死任何驱动的字段，全部按服务端给的 Field 渲染（docs/spec.md §6）。
//
// 密钥字段（Secret）只写不读（§12.3）：
//   - 接口返回 {"set": true} 表示已设置，界面显示「已设置」，输入框留空；
//   - 修改时留空表示保持原值，不提交该键；
//   - 修改了标记 Endpoint 的字段（端点 / 主机）时，全部可见密钥字段必须重新输入。
import type { DriverInfo, Field } from '@/api/types'

export type FormValues = Record<string, unknown>
export type FieldError = 'required' | 'number' | 'reenter'

export function isSecretSet(v: unknown): boolean {
  return !!v && typeof v === 'object' && (v as any).set === true
}

/** 字段默认值：bool 为 false，其余为空串。 */
export function defaultOf(f: Field): unknown {
  if (f.default !== undefined && f.default !== null) return f.default
  if (f.type === 'bool') return false
  if (f.type === 'select' && f.options?.length) return f.options[0].value
  return ''
}

function same(a: unknown, b: unknown): boolean {
  if (typeof a === 'boolean' || typeof b === 'boolean') return String(a) === String(b)
  return String(a ?? '') === String(b ?? '')
}

/** 按 show_if 判断是否显示；条件值可以是数组（任一相等即可）。 */
export function fieldVisible(f: Field, values: FormValues, fields: Field[] = []): boolean {
  if (!f.show_if) return true
  for (const [k, want] of Object.entries(f.show_if)) {
    const dep = fields.find((x) => x.key === k)
    const have = values[k] !== undefined ? values[k] : dep ? defaultOf(dep) : undefined
    if (Array.isArray(want)) {
      if (!want.some((w) => same(w, have))) return false
    } else if (!same(want, have)) return false
  }
  return true
}

export function visibleFields(fields: Field[], values: FormValues): Field[] {
  return fields.filter((f) => fieldVisible(f, values, fields))
}

/** 初始表单值：编辑时取已有配置（密钥字段一律留空），否则取默认值。 */
export function initialValues(fields: Field[], config?: Record<string, unknown>): FormValues {
  const out: FormValues = {}
  for (const f of fields) {
    const has = config && Object.prototype.hasOwnProperty.call(config, f.key)
    if (f.secret) out[f.key] = ''
    else if (has && !isSecretSet(config![f.key])) out[f.key] = config![f.key]
    else out[f.key] = defaultOf(f)
  }
  return out
}

function isEmpty(v: unknown) {
  return v === undefined || v === null || (typeof v === 'string' && v.trim() === '')
}

function coerce(f: Field, v: unknown): unknown {
  if (f.type === 'bool') return v === true || v === 'true'
  if (f.type === 'number') {
    if (isEmpty(v)) return undefined
    const n = Number(v)
    return Number.isFinite(n) ? n : NaN
  }
  if (f.secret || f.type === 'password' || f.type === 'textarea') return typeof v === 'string' ? v : String(v ?? '')
  return typeof v === 'string' ? v.trim() : v
}

export interface BuildOptions {
  mode: 'create' | 'edit'
  /** 编辑时服务端返回的原配置（密钥字段为 {"set": true}）。 */
  original?: Record<string, unknown>
  /** 已通过交互授权取得的字段（from_auth），不要求手填。 */
  authorized?: boolean
}

/** 是否修改了端点类字段（编辑时）。 */
export function endpointChanged(fields: Field[], values: FormValues, original?: Record<string, unknown>): boolean {
  if (!original) return false
  return fields.some((f) => f.endpoint && fieldVisible(f, values, fields) && !same(coerce(f, values[f.key]), original[f.key] ?? defaultOf(f)))
}

/**
 * 生成提交给接口的 config，并给出逐字段错误。
 * create：提交全部可见字段；edit：只提交改过的非密钥字段与填写了的密钥字段。
 */
export function buildConfig(fields: Field[], values: FormValues, opt: BuildOptions): { config: Record<string, unknown>; errors: Record<string, FieldError> } {
  const config: Record<string, unknown> = {}
  const errors: Record<string, FieldError> = {}
  const vis = visibleFields(fields, values)
  const reenter = opt.mode === 'edit' && endpointChanged(fields, values, opt.original)
  for (const f of vis) {
    const raw = values[f.key]
    if (f.from_auth && isEmpty(raw)) continue // 由扫码等交互授权写入
    if (f.secret) {
      const typed = !isEmpty(raw)
      const wasSet = isSecretSet(opt.original?.[f.key])
      if (typed) config[f.key] = coerce(f, raw)
      else if (opt.mode === 'edit' && reenter && wasSet) errors[f.key] = 'reenter'
      else if (f.required && !(opt.mode === 'edit' && wasSet) && !(opt.authorized && f.from_auth)) errors[f.key] = 'required'
      continue
    }
    const v = coerce(f, raw)
    if (f.type === 'number' && typeof v === 'number' && Number.isNaN(v)) {
      errors[f.key] = 'number'
      continue
    }
    if (f.required && f.type !== 'bool' && isEmpty(v)) {
      errors[f.key] = 'required'
      continue
    }
    if (opt.mode === 'create') {
      if (v !== undefined) config[f.key] = v
    } else {
      const before = opt.original?.[f.key] ?? defaultOf(f)
      if (!same(v ?? '', before)) config[f.key] = v === undefined ? null : v
    }
  }
  return { config, errors }
}

/** 交互授权（扫码）前需要提交的配置：只取可见的非密钥字段，例如登录方式。 */
export function authPrefill(fields: Field[], values: FormValues): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const f of visibleFields(fields, values)) {
    if (f.from_auth) continue
    const v = coerce(f, values[f.key])
    if (v !== undefined && !isEmpty(v)) out[f.key] = v
  }
  return out
}

/** 当前登录方式是否需要交互授权（DriverInfo.Auth.Modes 包含当前 mode_field 的值，或只有一种方式）。 */
export function needsInteractiveAuth(auth: { modes: string[]; mode_field?: string } | null | undefined, fields: Field[], values: FormValues): boolean {
  if (!auth || !auth.modes?.length) return false
  if (!auth.mode_field) return true
  const f = fields.find((x) => x.key === auth.mode_field)
  const v = values[auth.mode_field] ?? (f ? defaultOf(f) : undefined)
  return auth.modes.includes(String(v))
}

/**
 * Web 界面使用的字段：登录方式字段去掉需要内嵌浏览器的方式（auth.webview_modes，只有图形客户端能用）。
 * keep 为编辑时已保存的登录方式：即使是这类方式也保留，免得界面把已有配置显示成别的方式。
 */
export function webFields(d: Pick<DriverInfo, 'fields' | 'auth'>, keep?: unknown): Field[] {
  const hidden = d.auth?.webview_modes || []
  const mf = d.auth?.mode_field
  if (!hidden.length || !mf) return d.fields
  return d.fields.map((f) => {
    if (f.key !== mf || !f.options) return f
    const options = f.options.filter((o) => !hidden.includes(o.value) || (keep !== undefined && keep !== null && String(keep) === o.value))
    if (!options.length) return f
    const def = f.default !== undefined && options.some((o) => o.value === String(f.default)) ? f.default : options[0].value
    return { ...f, options, default: def }
  })
}

/** 登录方式是否需要客户端内嵌浏览器。 */
export function isWebViewMode(auth: DriverInfo['auth'], mode: unknown): boolean {
  return !!auth?.webview_modes?.includes(String(mode ?? ''))
}

/** 存储名规则（§7）：字母数字、汉字、_ . -，1~64 个字符。 */
export function validStorageName(name: string): boolean {
  return /^[A-Za-z0-9\p{Script=Han}_.-]{1,64}$/u.test(name) && name !== '.' && name !== '..'
}

export function fieldLabel(f: { label: string; label_en: string }, zh: boolean) {
  return zh ? f.label : f.label_en || f.label
}
export function fieldHelp(f: Field, zh: boolean) {
  return zh ? f.help || '' : f.help_en || f.help || ''
}
