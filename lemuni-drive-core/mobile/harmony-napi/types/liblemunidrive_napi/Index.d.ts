/*
 * LemuniDrive 内核 NAPI 模块（liblemunidrive_napi.so）的 ArkTS 类型声明。
 *
 *   import core from 'liblemunidrive_napi.so';
 *   await core.start(getContext().filesDir + '/lemuni-drive', '{"log_level":"info"}');
 *   const r = await core.call('GET', '/api/v1/info');
 *   const info = JSON.parse(util.TextDecoder.create('utf-8').decodeToString(new Uint8Array(r.body)));
 *
 * 所有接口与桌面端相同（docs/spec.md §15），身份为本机所有者。返回 Promise 的函数在独立线程上执行，不阻塞 UI。
 * 接口层的 4xx / 5xx 照常放在 status 与 body 里；只有内核没运行、参数不正确等情况才 reject。
 */

/** 一次请求的完整响应。 */
export interface Response {
  /** HTTP 状态码。 */
  status: number;
  /** 响应头 JSON：{"Content-Type": ["application/json"]}。 */
  headersJSON: string;
  /** 响应体。 */
  body: ArrayBuffer;
}

/** 流式响应的打开结果。 */
export interface StreamInfo {
  /** 句柄，用完必须 streamClose。 */
  handle: number;
  status: number;
  headersJSON: string;
}

/** 内核版本号。 */
export const version: () => string;

/** 内核是否在运行。 */
export const isRunning: () => boolean;

/**
 * 启动内核。dataDir 为 App 私有目录下的绝对路径（如 context.filesDir + '/lemuni-drive'）。
 * optionsJSON 可选：{"log_level","timezone","master_key","temp_dir","server_enabled","listen", ...}。
 * 同一时间只能有一个内核；stop 之后可以再次 start。
 */
export const start: (dataDir: string, optionsJSON?: string) => Promise<void>;

/** 停止内核（结束进行中的请求与流、停止传输与定时任务、关闭 Web 端）。 */
export const stop: () => Promise<void>;

/**
 * 调用 /api/v1 接口并取完整响应（响应上限 64 MiB，大文件请用 streamOpen）。
 * path 以 / 开头，可带查询参数；headersJSON 为 JSON 对象，值为字符串或字符串数组。
 * 事件流请用 eventsOpen。
 */
export const call: (method: string, path: string, headersJSON?: string,
  body?: ArrayBuffer | Uint8Array | string) => Promise<Response>;

/** 发起请求并在响应头就绪后返回句柄（大文件下载，可带 Range 请求头）。 */
export const streamOpen: (method: string, path: string, headersJSON?: string) => Promise<StreamInfo>;

/** 读最多 max 字节（默认 1 MiB，上限 4 MiB）；返回长度为 0 表示读完。 */
export const streamRead: (handle: number, max?: number) => Promise<ArrayBuffer>;

/** 关闭流（可重复调用；进行中的 streamRead 会 reject）。 */
export const streamClose: (handle: number) => void;

/** 发起请求体分块写入的请求（PUT /api/v1/fs/content、PUT /api/v1/uploads/{id} 等）；contentLength 未知时不传或传 -1。 */
export const uploadOpen: (method: string, path: string, headersJSON?: string, contentLength?: number) => Promise<number>;

/** 写一块请求体；同一句柄请等上一块写完再写下一块。 */
export const uploadWrite: (handle: number, data: ArrayBuffer | Uint8Array) => Promise<void>;

/** 结束请求体并取响应（句柄随之释放）。 */
export const uploadFinish: (handle: number) => Promise<Response>;

/** 放弃上传。 */
export const uploadAbort: (handle: number) => void;

/** 订阅事件流（GET /api/v1/events），query 为附加查询参数（不带 ?）。 */
export const eventsOpen: (query?: string) => Promise<number>;

/**
 * 等待下一条事件，返回 JSON：{"event": "task.progress", "data": {...}}。
 * 返回空字符串表示事件流已结束（eventsClose 或内核停止）。
 */
export const eventsNext: (handle: number) => Promise<string>;

/** 结束订阅；等待中的 eventsNext 会以空字符串返回。 */
export const eventsClose: (handle: number) => void;
