import { fileIo } from '@kit.CoreFileKit';
import { api, q } from '../core/Api';
import { previewKind } from '../core/Format';
import { Entry } from '../core/Types';
import { app } from './AppModel';
import { digest, uriOf } from './FileActions';

/**
 * 缩略图（docs/spec.md §15.6）：GET /api/v1/fs/thumb?path=…&size=small|large，经 api（管理远程服务器时自动走
 * /remotes/{id}/proxy，带服务器登录凭据）。结果写进 cacheDir/thumb/（键含管理目标、路径、修改时间、大小与规格，
 * 文件变了自然换键），内存里记住「键 → 本地地址」与「没有缩略图」；同时最多 4 个请求在路上，同一个键只请求一次。
 * 没有缩略图（404 not_supported）或请求失败时返回空字符串，界面走原来的办法（驱动给的 https 缩略图地址、类型图标）。
 */

const MAX_RUNNING: number = 4;
const MEM_LIMIT: number = 4000;

export const THUMB_DIR: string = 'thumb';

class ThumbService {
  /** 键 → 本地文件地址（file://…）；空字符串表示内核说没有 */
  private mem: Map<string, string> = new Map<string, string>();
  private inflight: Map<string, Promise<string>> = new Map<string, Promise<string>>();
  private running: number = 0;
  private waiting: (() => void)[] = [];

  /** 只给图片、视频请求缩略图（其他类型内核也只会说没有）。 */
  wants(e: Entry): boolean {
    if (e.is_dir || (e.kind !== undefined && e.kind.length > 0 && e.kind !== 'file')) {
      return false;
    }
    const k = previewKind(e);
    return k === 'image' || k === 'video';
  }

  private key(e: Entry, size: string): string {
    return api.target + '\u0000' + e.path + '\u0000' + (e.mod_time ?? '') + '\u0000' + (e.size ?? 0) + '\u0000' + size;
  }

  /** 已知结果（同步）：地址、''（没有）或 undefined（还不知道）。 */
  peek(e: Entry, size: string): string | undefined {
    return this.mem.get(this.key(e, size));
  }

  /** 取缩略图的本地地址；没有时为空字符串。 */
  get(e: Entry, size: string): Promise<string> {
    const k = this.key(e, size);
    const known = this.mem.get(k);
    if (known !== undefined) {
      return Promise.resolve(known);
    }
    const running = this.inflight.get(k);
    if (running !== undefined) {
      return running;
    }
    const p = this.load(e, size, k).finally(() => {
      this.inflight.delete(k);
    });
    this.inflight.set(k, p);
    return p;
  }

  /** 清掉内存里的结果（设置里清除缓存后）。 */
  clear(): void {
    this.mem.clear();
  }

  private remember(k: string, v: string): void {
    if (this.mem.size >= MEM_LIMIT) {
      const first = this.mem.keys().next();
      if (!first.done) {
        this.mem.delete(first.value);
      }
    }
    this.mem.set(k, v);
  }

  private async acquire(): Promise<void> {
    if (this.running < MAX_RUNNING) {
      this.running++;
      return;
    }
    await new Promise<void>((resolve) => {
      this.waiting.push(resolve);
    });
    this.running++;
  }

  private release(): void {
    this.running--;
    const next = this.waiting.shift();
    if (next !== undefined) {
      next();
    }
  }

  private async load(e: Entry, size: string, k: string): Promise<string> {
    const ctx = app.context;
    if (ctx === null || api.offline) {
      return '';
    }
    const dir = ctx.cacheDir + '/' + THUMB_DIR;
    const file = dir + '/' + digest(k) + (size === 'large' ? '-l' : '-s');
    // 磁盘上已有（上次打开时取过）：不再请求
    try {
      if (fileIo.accessSync(file)) {
        const u = uriOf(file);
        this.remember(k, u);
        return u;
      }
    } catch (err) {
      // 当作没有
    }
    await this.acquire();
    try {
      const r = await api.raw('GET', '/fs/thumb?' + q().add('path', e.path).add('size', size).toString(), null);
      if (r.status === 404) {
        this.remember(k, '');
        return '';
      }
      if (r.status < 200 || r.status >= 300 || r.body.byteLength === 0) {
        // 暂时性失败（网络、登录失效）：不记住，下次出现再试
        return '';
      }
      fileIo.mkdirSync(dir, true);
      const tmp = file + '.part';
      const fd = fileIo.openSync(tmp, fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC);
      try {
        fileIo.writeSync(fd.fd, r.body);
      } finally {
        fileIo.closeSync(fd);
      }
      fileIo.renameSync(tmp, file);
      const u = uriOf(file);
      this.remember(k, u);
      return u;
    } catch (err) {
      return '';
    } finally {
      this.release();
    }
  }
}

export const thumbs: ThumbService = new ThumbService();
