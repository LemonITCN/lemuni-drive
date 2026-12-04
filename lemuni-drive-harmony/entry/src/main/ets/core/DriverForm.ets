import { DriverAuth, Field } from './Types';

/**
 * 驱动配置表单（vfs.DriverInfo.Fields）的纯逻辑，与 Web 的 lib/driverForm.ts 同一套规则：
 * 显示条件、初始值、校验、提交内容。界面不写死任何驱动的字段，全部按服务端给的 Field 渲染（spec §6）。
 *
 * 表单值一律存成字符串（开关为 'true' / 'false'），提交时按字段类型转换。
 * 密钥字段只写不读（§12.3）：接口返回 {"set": true} 表示已设置，输入框留空；修改时留空表示保持原值；
 * 改了标记 endpoint 的字段（端点 / 主机）时，全部可见密钥字段必须重新输入。
 *
 * 客户端能内嵌官方登录页，所以登录方式不做过滤（Web 才需要隐藏 webview_modes）。
 */

export type FormValues = Record<string, string>;

export function isSecretSet(v: Object | null | undefined): boolean {
  if (v === null || v === undefined || typeof v !== 'object' || Array.isArray(v)) {
    return false;
  }
  return (v as Record<string, Object>)['set'] === true;
}

/** JSON 值转表单字符串。 */
export function valueText(v: Object | null | undefined): string {
  if (v === null || v === undefined) {
    return '';
  }
  if (typeof v === 'boolean') {
    return (v as boolean) ? 'true' : 'false';
  }
  if (typeof v === 'number' || typeof v === 'string') {
    return String(v);
  }
  return '';
}

export function defaultOf(f: Field): string {
  if (f.default !== undefined && f.default !== null) {
    return valueText(f.default);
  }
  if (f.type === 'bool') {
    return 'false';
  }
  if (f.type === 'select' && f.options !== undefined && f.options.length > 0) {
    return f.options[0].value;
  }
  return '';
}

function findField(fields: Field[], key: string): Field | undefined {
  for (let i = 0; i < fields.length; i++) {
    if (fields[i].key === key) {
      return fields[i];
    }
  }
  return undefined;
}

function valueOf(fields: Field[], values: FormValues, key: string): string {
  const v = values[key];
  if (v !== undefined) {
    return v;
  }
  const dep = findField(fields, key);
  return dep !== undefined ? defaultOf(dep) : '';
}

/** 按 show_if 判断是否显示；条件值可以是数组（任一相等即可）。 */
export function fieldVisible(f: Field, values: FormValues, fields: Field[]): boolean {
  if (f.show_if === undefined || f.show_if === null) {
    return true;
  }
  const keys = Object.keys(f.show_if);
  for (let i = 0; i < keys.length; i++) {
    const want = f.show_if[keys[i]];
    const have = valueOf(fields, values, keys[i]);
    if (Array.isArray(want)) {
      const list = want as Object[];
      let any = false;
      for (let j = 0; j < list.length; j++) {
        if (valueText(list[j]) === have) {
          any = true;
          break;
        }
      }
      if (!any) {
        return false;
      }
    } else if (valueText(want) !== have) {
      return false;
    }
  }
  return true;
}

export function visibleFields(fields: Field[], values: FormValues): Field[] {
  return fields.filter((f: Field) => fieldVisible(f, values, fields));
}

/** 初始表单值：编辑时取已有配置（密钥字段一律留空），否则取默认值。 */
export function initialValues(fields: Field[], config?: Record<string, Object>): FormValues {
  const out: FormValues = {};
  for (let i = 0; i < fields.length; i++) {
    const f = fields[i];
    const has = config !== undefined && config[f.key] !== undefined;
    if (f.secret) {
      out[f.key] = '';
    } else if (has && config !== undefined && !isSecretSet(config[f.key])) {
      out[f.key] = valueText(config[f.key]);
    } else {
      out[f.key] = defaultOf(f);
    }
  }
  return out;
}

function isEmpty(v: string | undefined): boolean {
  return v === undefined || v.trim().length === 0;
}

/** 按字段类型转换；数字非法返回 NaN，空数字返回 null。 */
function coerce(f: Field, v: string | undefined): Object | null {
  const s = v ?? '';
  if (f.type === 'bool') {
    return s === 'true';
  }
  if (f.type === 'number') {
    if (isEmpty(s)) {
      return null;
    }
    const n = Number(s.trim());
    return Number.isFinite(n) ? n : NaN;
  }
  if (f.secret || f.type === 'password' || f.type === 'textarea') {
    return s;
  }
  return s.trim();
}

function sameValue(a: Object | null, b: Object | null | undefined): boolean {
  return valueText(a) === valueText(b);
}

/** 编辑时是否修改了端点类字段。 */
export function endpointChanged(fields: Field[], values: FormValues, original?: Record<string, Object>): boolean {
  if (original === undefined) {
    return false;
  }
  for (let i = 0; i < fields.length; i++) {
    const f = fields[i];
    if (!f.endpoint || !fieldVisible(f, values, fields)) {
      continue;
    }
    const before: Object | null = original[f.key] !== undefined ? original[f.key] : defaultOf(f);
    if (!sameValue(coerce(f, values[f.key]), before)) {
      return true;
    }
  }
  return false;
}

export class BuildResult {
  config: Record<string, Object | null> = {};
  /** 字段 → required / number / reenter */
  errors: Record<string, string> = {};
  configCount: number = 0;
  errorCount: number = 0;
}

/**
 * 生成提交给接口的 config，并给出逐字段错误。
 * create：提交全部可见字段；edit：只提交改过的非密钥字段与填写了的密钥字段。
 */
export function buildConfig(fields: Field[], values: FormValues, mode: string, original: Record<string, Object> | undefined,
  authorized: boolean): BuildResult {
  const r = new BuildResult();
  const vis = visibleFields(fields, values);
  const editing = mode === 'edit';
  const reenter = editing && endpointChanged(fields, values, original);
  for (let i = 0; i < vis.length; i++) {
    const f = vis[i];
    const raw = values[f.key];
    if (f.from_auth && isEmpty(raw)) {
      continue; // 由扫码等交互授权写入
    }
    if (f.secret) {
      const typed = !isEmpty(raw);
      const wasSet = original !== undefined && isSecretSet(original[f.key]);
      if (typed) {
        r.config[f.key] = coerce(f, raw);
      } else if (editing && reenter && wasSet) {
        r.errors[f.key] = 'reenter';
      } else if (f.required && !(editing && wasSet) && !(authorized && f.from_auth)) {
        r.errors[f.key] = 'required';
      }
      continue;
    }
    const v = coerce(f, raw);
    if (f.type === 'number' && typeof v === 'number' && Number.isNaN(v as number)) {
      r.errors[f.key] = 'number';
      continue;
    }
    if (f.required && f.type !== 'bool' && (v === null || valueText(v).length === 0)) {
      r.errors[f.key] = 'required';
      continue;
    }
    if (!editing) {
      if (v !== null) {
        r.config[f.key] = v;
      }
    } else {
      const before: Object | null = original !== undefined && original[f.key] !== undefined ? original[f.key] : defaultOf(f);
      if (!sameValue(v, before)) {
        r.config[f.key] = v;
      }
    }
  }
  r.configCount = Object.keys(r.config).length;
  r.errorCount = Object.keys(r.errors).length;
  return r;
}

/** 交互授权（扫码）前需要提交的配置：可见且已填写的字段（例如登录方式、开放平台的 AppKey），不含由登录得到的字段。 */
export function authPrefill(fields: Field[], values: FormValues): Record<string, Object> {
  const out: Record<string, Object> = {};
  const vis = visibleFields(fields, values);
  for (let i = 0; i < vis.length; i++) {
    const f = vis[i];
    if (f.from_auth) {
      continue;
    }
    const v = coerce(f, values[f.key]);
    if (v !== null && valueText(v).length > 0) {
      out[f.key] = v;
    }
  }
  return out;
}

/** 当前登录方式是否需要交互授权（auth.modes 包含当前 mode_field 的值，或没有 mode_field）。 */
export function needsInteractiveAuth(auth: DriverAuth | null | undefined, fields: Field[], values: FormValues): boolean {
  if (auth === null || auth === undefined || auth.modes === undefined || auth.modes.length === 0) {
    return false;
  }
  if (auth.mode_field === undefined || auth.mode_field.length === 0) {
    return true;
  }
  return auth.modes.includes(valueOf(fields, values, auth.mode_field));
}

/** 登录方式是否需要内嵌浏览器（官方登录页）。 */
export function isWebViewMode(auth: DriverAuth | null | undefined, mode: string): boolean {
  if (auth === null || auth === undefined || auth.webview_modes === undefined) {
    return false;
  }
  return auth.webview_modes.includes(mode);
}
