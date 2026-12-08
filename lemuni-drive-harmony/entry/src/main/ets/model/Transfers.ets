import core from 'liblemunidrive_napi.so';
import { fileIo } from '@kit.CoreFileKit';
import { api, CLIENT_CAPS, CLIENT_CAPS_HEADER, decodeText, errorFrom, errText, itemsOf, q } from '../core/Api';
import { joinPath } from '../core/Format';
import { t } from '../core/I18n';
import { Task } from '../core/Types';
import { app } from './AppModel';

/**
 * 传输：本机发起的上传（系统文件 → 存储）与下载（存储 → 系统文件），以及内核里的传输任务（/tasks，§8.2）。
 * 上传下载都经绑定层的流式接口分块读写（每块 1 MiB），不把整个文件读进内存。
 */

const CHUNK: number = 1024 * 1024;

@ObservedV2
export class LocalTransfer {
  id: number = 0;
  /** upload / download */
  kind: string = 'upload';
  name: string = '';
  /** 存储里的路径（上传的目标 / 下载的来源） */
  path: string = '';
  @Trace done: number = 0;
  @Trace total: number = -1;
  /** running / done / failed / canceled */
  @Trace state: string = 'running';
  @Trace error: string = '';
  @Trace speed: number = 0;
  started: number = Date.now();
  canceled: boolean = false;
  private lastAt: number = 0;
  private lastDone: number = 0;

  progress(n: number): void {
    this.done += n;
    const now = Date.now();
    if (this.lastAt === 0) {
      this.lastAt = now;
      this.lastDone = this.done;
    } else if (now - this.lastAt >= 800) {
      this.speed = (this.done - this.lastDone) * 1000 / (now - this.lastAt);
      this.lastAt = now;
      this.lastDone = this.done;
    }
  }
}

export class StreamHeaders {
  static of(extra: Record<string, string>): string {
    const h: Record<string, string> = {};
    h[CLIENT_CAPS_HEADER] = CLIENT_CAPS;
    Object.keys(extra).forEach((k: string) => {
      h[k] = extra[k];
    });
    return JSON.stringify(h);
  }
}

@ObservedV2
export class Transfers {
  @Trace local: LocalTransfer[] = [];
  @Trace tasks: Task[] = [];
  @Trace tasksError: string = '';
  private seq: number = 0;
  private listening: boolean = false;

  get activeCount(): number {
    let n = 0;
    this.local.forEach((x: LocalTransfer) => {
      if (x.state === 'running') {
        n++;
      }
    });
    this.tasks.forEach((x: Task) => {
      if (x.state === 'running' || x.state === 'queued') {
        n++;
      }
    });
    return n;
  }

  listen(): void {
    if (this.listening) {
      return;
    }
    this.listening = true;
    app.onEvent((ev: string, data: Record<string, Object>) => {
      if (ev === 'task.progress' || ev === 'task.done') {
        this.applyEvent(data as Object as Task, ev === 'task.done');
      }
    });
  }

  /** 事件流里的任务只带进度相关字段：合并进已有任务（不能整条替换，否则创建时间等字段会丢）；
   *  没见过的任务或任务结束时重新拉一次列表。 */
  private applyEvent(ev: Task, done: boolean): void {
    if (ev === undefined || ev === null || ev.id === undefined) {
      return;
    }
    const list = this.tasks.slice();
    const i = list.findIndex((x: Task) => x.id === ev.id);
    if (i < 0 || done) {
      if (i >= 0) {
        list[i] = mergeTask(list[i], ev);
        this.tasks = list;
      }
      this.loadTasks();
      return;
    }
    list[i] = mergeTask(list[i], ev);
    this.tasks = list;
  }

  /** 收到任务（事件流推送或刚创建）：按 ID 更新或加到最前。 */
  applyTask(tk: Task): void {
    if (tk === undefined || tk === null || tk.id === undefined) {
      return;
    }
    const list = this.tasks.slice();
    const i = list.findIndex((x: Task) => x.id === tk.id);
    if (i >= 0) {
      list[i] = tk;
    } else {
      list.unshift(tk);
    }
    this.tasks = list;
  }

  async loadTasks(): Promise<void> {
    try {
      const r = await api.get<Object>('/tasks?' + q().add('limit', 200).toString());
      this.tasks = itemsOf<Task>(r);
      this.tasksError = '';
    } catch (e) {
      this.tasksError = errText(e as Error);
    }
  }

  async cancelTask(id: string): Promise<void> {
    await api.post<Object>('/tasks/' + encodeURIComponent(id) + '/cancel');
    await this.loadTasks();
  }

  async retryTask(id: string): Promise<void> {
    await api.post<Object>('/tasks/' + encodeURIComponent(id) + '/retry');
    await this.loadTasks();
  }

  private add(kind: string, name: string, path: string): LocalTransfer {
    const x = new LocalTransfer();
    x.id = ++this.seq;
    x.kind = kind;
    x.name = name;
    x.path = path;
    const list = this.local.slice();
    list.unshift(x);
    this.local = list;
    return x;
  }

  clearFinished(): void {
    this.local = this.local.filter((x: LocalTransfer) => x.state === 'running');
  }

  cancel(x: LocalTransfer): void {
    x.canceled = true;
  }

  /** 上传系统文件（uri 来自文件选择器）到 dir 目录。重名时自动改名（conflict=rename）。 */
  async upload(uri: string, name: string, dir: string): Promise<boolean> {
    const x = this.add('upload', name, joinPath(dir, name));
    let file: fileIo.File | null = null;
    let handle = 0;
    try {
      file = fileIo.openSync(uri, fileIo.OpenMode.READ_ONLY);
      x.total = fileIo.statSync(file.fd).size;
      const path = api.url('/fs/content?' + q().add('path', x.path).add('conflict', 'rename').toString());
      handle = await core.uploadOpen('PUT', path, StreamHeaders.of({ 'Content-Type': 'application/octet-stream' }), x.total);
      const buf = new ArrayBuffer(CHUNK);
      for (; ;) {
        if (x.canceled) {
          core.uploadAbort(handle);
          handle = 0;
          x.state = 'canceled';
          return false;
        }
        const n = await fileIo.read(file.fd, buf);
        if (n <= 0) {
          break;
        }
        await core.uploadWrite(handle, n === CHUNK ? buf : buf.slice(0, n));
        x.progress(n);
      }
      const r = await core.uploadFinish(handle);
      handle = 0;
      if (r.status < 200 || r.status >= 300) {
        throw errorFrom(r.status, decodeText(r.body));
      }
      x.state = 'done';
      return true;
    } catch (e) {
      if (handle > 0) {
        core.uploadAbort(handle);
      }
      x.error = errText(e as Error);
      x.state = x.canceled ? 'canceled' : 'failed';
      return false;
    } finally {
      if (file !== null) {
        fileIo.closeSync(file);
      }
    }
  }

  /** 下载存储里的文件到 dest（系统文件 uri 或应用沙箱路径）。track=false 时不进传输列表（预览、分享用的缓存）。 */
  async download(path: string, name: string, dest: string, track: boolean = true): Promise<boolean> {
    const x = track ? this.add('download', name, path) : new LocalTransfer();
    let file: fileIo.File | null = null;
    let handle = 0;
    try {
      const info = await core.streamOpen('GET', api.url('/fs/content?' + q().add('path', path).toString()), StreamHeaders.of({}));
      handle = info.handle;
      if (info.status < 200 || info.status >= 300) {
        const body = await core.streamRead(handle, 64 * 1024);
        throw errorFrom(info.status, decodeText(body));
      }
      const len = Number(headerOf(info.headersJSON, 'Content-Length'));
      x.total = Number.isFinite(len) && len >= 0 ? len : -1;
      // 系统「另存为」给的是已经建好的文件 uri（不能再带 CREATE）；缓存目录给的是沙箱路径
      const mode = dest.startsWith('file://') ? fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC :
        fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC;
      file = fileIo.openSync(dest, mode);
      for (; ;) {
        if (x.canceled) {
          x.state = 'canceled';
          return false;
        }
        const chunk = await core.streamRead(handle, CHUNK);
        if (chunk.byteLength === 0) {
          break;
        }
        await fileIo.write(file.fd, chunk);
        x.progress(chunk.byteLength);
      }
      x.state = 'done';
      return true;
    } catch (e) {
      x.error = errText(e as Error);
      x.state = x.canceled ? 'canceled' : 'failed';
      if (!track) {
        throw e as Error;
      }
      return false;
    } finally {
      if (handle > 0) {
        core.streamClose(handle);
      }
      if (file !== null) {
        fileIo.closeSync(file);
      }
    }
  }

  /** 读文本预览：最多 maxBytes 字节（Range 请求），返回文字与是否被截断。 */
  async readText(path: string, maxBytes: number): Promise<TextPreview> {
    const r = await api.raw('GET', '/fs/content?' + q().add('path', path).toString(), null,
      { 'Range': 'bytes=0-' + (maxBytes - 1) });
    if (r.status < 200 || r.status >= 300) {
      throw errorFrom(r.status, r.text());
    }
    const out = new TextPreview();
    out.text = r.text();
    const cr = r.header('Content-Range');
    const total = cr.length > 0 ? Number(cr.split('/')[1]) : r.body.byteLength;
    out.truncated = Number.isFinite(total) && total > r.body.byteLength;
    return out;
  }
}

export class TextPreview {
  text: string = '';
  truncated: boolean = false;
}

function headerOf(headersJSON: string, name: string): string {
  try {
    const h = JSON.parse(headersJSON) as Record<string, string[]>;
    const want = name.toLowerCase();
    const keys = Object.keys(h);
    for (let i = 0; i < keys.length; i++) {
      if (keys[i].toLowerCase() === want && h[keys[i]].length > 0) {
        return h[keys[i]][0];
      }
    }
  } catch (e) {
    return '';
  }
  return '';
}

export const transfers: Transfers = new Transfers();

/** 上传结果的统一提示。 */
export function uploadSummary(ok: number, failed: number): string {
  return failed === 0 ? t('upload.done', ok) : t('upload.partial', ok, failed);
}

/** 用事件里带了的字段覆盖旧任务，没带的保留。 */
function mergeTask(old: Task, ev: Task): Task {
  const merged: Task = {
    id: old.id,
    spec: ev.spec !== undefined ? ev.spec : old.spec,
    state: ev.state !== undefined ? ev.state : old.state,
    error: ev.error !== undefined ? ev.error : old.error,
    files_total: ev.files_total !== undefined ? ev.files_total : old.files_total,
    files_done: ev.files_done !== undefined ? ev.files_done : old.files_done,
    files_failed: ev.files_failed !== undefined ? ev.files_failed : old.files_failed,
    bytes_total: ev.bytes_total !== undefined ? ev.bytes_total : old.bytes_total,
    bytes_done: ev.bytes_done !== undefined ? ev.bytes_done : old.bytes_done,
    speed: ev.speed !== undefined ? ev.speed : old.speed,
    created: ev.created !== undefined ? ev.created : old.created,
    finished: ev.finished !== undefined ? ev.finished : old.finished
  };
  return merged;
}
