import core from 'liblemunidrive_napi.so';
import { util } from '@kit.ArkTS';
import { has, t } from './I18n';

/**
 * 调用进程内内核的 /api/v1 接口（docs/spec.md §15，绑定层见 lemuni-drive-core/mobile）。
 * - 身份是本机所有者，不需要登录与 CSRF；
 * - 每个请求都声明客户端能力 X-Lemuni-Client-Caps: webview（能内嵌官方登录页，docs/drivers.md §3.1）；
 * - 「管理远程服务器」时把请求转发到 /api/v1/remotes/{id}/proxy/...（spec §11），由 target 切换；
 * - 错误统一成 ApiError（{"error": {"code", "message", "detail"}}）。
 */

export const BASE: string = '/api/v1';
export const CLIENT_CAPS_HEADER: string = 'X-Lemuni-Client-Caps';
export const CLIENT_CAPS: string = 'webview';

export class ApiError extends Error {
  status: number;
  code: string;
  detail: Record<string, Object> | null;

  constructor(status: number, code: string, message: string, detail: Record<string, Object> | null) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

interface ErrInner {
  code?: string;
  message?: string;
  detail?: Record<string, Object>;
}

interface ErrBody {
  error?: ErrInner;
}

/** 查询参数（值为空的跳过）。 */
export class Query {
  private parts: string[] = [];

  add(k: string, v: string | number | boolean | undefined | null): Query {
    if (v === undefined || v === null) {
      return this;
    }
    const s = String(v);
    if (s.length === 0) {
      return this;
    }
    this.parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(s));
    return this;
  }

  toString(): string {
    return this.parts.join('&');
  }
}

export function q(): Query {
  return new Query();
}

const decoder: util.TextDecoder = util.TextDecoder.create('utf-8', { ignoreBOM: true });

export function decodeText(buf: ArrayBuffer): string {
  if (buf.byteLength === 0) {
    return '';
  }
  return decoder.decodeToString(new Uint8Array(buf), { stream: false });
}

/** 读取任意 JSON 结果的 items（接口有的直接返回数组，有的返回 {items}）。 */
export function itemsOf<T>(v: Object | null | undefined): T[] {
  if (v === null || v === undefined) {
    return [];
  }
  if (Array.isArray(v)) {
    return v as T[];
  }
  const items = (v as Record<string, Object>)['items'];
  if (items !== undefined && items !== null && Array.isArray(items)) {
    return items as T[];
  }
  return [];
}

export class RawResponse {
  status: number = 0;
  headersJSON: string = '';
  body: ArrayBuffer = new ArrayBuffer(0);

  header(name: string): string {
    try {
      const h = JSON.parse(this.headersJSON) as Record<string, string[]>;
      const want = name.toLowerCase();
      const keys = Object.keys(h);
      for (let i = 0; i < keys.length; i++) {
        if (keys[i].toLowerCase() === want) {
          const v = h[keys[i]];
          return Array.isArray(v) && v.length > 0 ? String(v[0]) : '';
        }
      }
    } catch (e) {
      return '';
    }
    return '';
  }

  text(): string {
    return decodeText(this.body);
  }
}

/** 把非 2xx 响应转成 ApiError。 */
export function errorFrom(status: number, text: string): ApiError {
  let code = 'http_' + status;
  let message = '';
  let detail: Record<string, Object> | null = null;
  try {
    const b = JSON.parse(text) as ErrBody;
    if (b.error !== undefined && b.error !== null) {
      code = b.error.code ?? code;
      message = b.error.message ?? '';
      detail = b.error.detail ?? null;
    }
  } catch (e) {
    message = text.length > 200 ? text.substring(0, 200) : text;
  }
  return new ApiError(status, code, message, detail);
}

export class ApiClient {
  /** 管理目标：0 为本机；否则为远程服务器 ID。 */
  target: number = 0;
  /** 自测模式：内核没有启动，请求一律失败（界面显示示例数据） */
  offline: boolean = false;

  /** 组装完整地址。path 相对 /api/v1（以 / 开头，可带查询参数）；local=true 时忽略远程管理目标。 */
  url(path: string, local: boolean = false): string {
    if (path.startsWith('/api/')) {
      return path;
    }
    if (!local && this.target > 0) {
      return BASE + '/remotes/' + this.target + '/proxy' + path;
    }
    return BASE + path;
  }

  headers(extra?: Record<string, string>): string {
    const h: Record<string, string> = {};
    h[CLIENT_CAPS_HEADER] = CLIENT_CAPS;
    if (extra !== undefined) {
      const keys = Object.keys(extra);
      for (let i = 0; i < keys.length; i++) {
        h[keys[i]] = extra[keys[i]];
      }
    }
    return JSON.stringify(h);
  }

  /** 原始请求（不检查状态码）。 */
  async raw(method: string, path: string, body: string | ArrayBuffer | null, extra?: Record<string, string>,
    local: boolean = false): Promise<RawResponse> {
    if (this.offline) {
      throw new Error('offline');
    }
    const r = body === null
      ? await core.call(method, this.url(path, local), this.headers(extra))
      : await core.call(method, this.url(path, local), this.headers(extra), body);
    const out = new RawResponse();
    out.status = r.status;
    out.headersJSON = r.headersJSON;
    out.body = r.body;
    return out;
  }

  /** JSON 请求：body 为 null 时不带请求体。非 2xx 抛 ApiError。返回解析后的 JSON（空响应为 null）。 */
  async json(method: string, path: string, body: Object | null = null, local: boolean = false): Promise<Object | null> {
    const extra: Record<string, string> = {};
    let payload: string | null = null;
    if (body !== null) {
      extra['Content-Type'] = 'application/json';
      payload = JSON.stringify(body);
    }
    const r = await this.raw(method, path, payload, extra, local);
    const text = r.text();
    if (r.status < 200 || r.status >= 300) {
      throw errorFrom(r.status, text);
    }
    if (text.trim().length === 0) {
      return null;
    }
    return JSON.parse(text) as Object;
  }

  async get<T>(path: string, local: boolean = false): Promise<T> {
    return (await this.json('GET', path, null, local)) as T;
  }

  async post<T>(path: string, body: Object | null = null, local: boolean = false): Promise<T> {
    return (await this.json('POST', path, body ?? new EmptyBody(), local)) as T;
  }

  async patch<T>(path: string, body: Object, local: boolean = false): Promise<T> {
    return (await this.json('PATCH', path, body, local)) as T;
  }

  async put<T>(path: string, body: Object, local: boolean = false): Promise<T> {
    return (await this.json('PUT', path, body, local)) as T;
  }

  async del(path: string, local: boolean = false): Promise<void> {
    await this.json('DELETE', path, null, local);
  }
}

class EmptyBody {
}

export const api: ApiClient = new ApiClient();

/** 错误的显示文字：优先服务端的 message，其次按错误码给通用说明。 */
export function errText(e: Object | null | undefined): string {
  if (e instanceof ApiError) {
    if (e.message.length > 0) {
      return e.message;
    }
    const k = 'err.' + e.code;
    return has(k) ? t(k) : t('err.generic', e.code);
  }
  if (e instanceof Error) {
    return e.message.length > 0 ? e.message : t('err.unknown');
  }
  if (typeof e === 'string') {
    return e as string;
  }
  return t('err.unknown');
}

export function isApiError(e: Object | null | undefined, code: string): boolean {
  return e instanceof ApiError && e.code === code;
}
