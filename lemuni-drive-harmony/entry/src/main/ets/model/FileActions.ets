import { picker, fileIo, fileUri } from '@kit.CoreFileKit';
import { photoAccessHelper } from '@kit.MediaLibraryKit';
import { systemShare } from '@kit.ShareKit';
import { uniformTypeDescriptor } from '@kit.ArkData';
import { filePreview } from '@kit.PreviewKit';
import { cryptoFramework } from '@kit.CryptoArchitectureKit';
import { util } from '@kit.ArkTS';
import { extOf, mimeOf } from '../core/Format';
import { t } from '../core/I18n';
import { Entry } from '../core/Types';
import { app } from './AppModel';
import { browser } from './Browser';
import { transfers, uploadSummary } from './Transfers';

/**
 * 与系统打交道的文件操作：选文件 / 照片上传、保存到本机、分享给其他应用、系统预览。
 * 预览与分享用的临时文件放在应用缓存目录（cacheDir/preview、cacheDir/share），按路径哈希分目录，离开预览即可被系统清理。
 */

function nameFromUri(uri: string): string {
  const s = uri.split('?')[0];
  const i = s.lastIndexOf('/');
  const raw = i >= 0 ? s.substring(i + 1) : s;
  try {
    return decodeURIComponent(raw);
  } catch (e) {
    return raw;
  }
}

/** 上传一组本机文件（uri）到 dir：系统选择器选的、别的应用分享进来的。 */
export async function uploadAll(uris: string[], dir: string): Promise<void> {
  if (uris.length === 0) {
    return;
  }
  app.showToast(t('upload.started', uris.length));
  let ok = 0;
  let failed = 0;
  for (let i = 0; i < uris.length; i++) {
    if (await transfers.upload(uris[i], nameFromUri(uris[i]), dir)) {
      ok++;
    } else {
      failed++;
    }
  }
  app.showToast(uploadSummary(ok, failed), failed > 0);
  browser.refreshDir(dir);
}

/** 从系统文件管理选文件上传到 dir。 */
export async function pickFilesAndUpload(dir: string): Promise<void> {
  try {
    const p = new picker.DocumentViewPicker(app.context!);
    const opt = new picker.DocumentSelectOptions();
    opt.maxSelectNumber = 50;
    const uris = await p.select(opt);
    await uploadAll(uris, dir);
  } catch (e) {
    app.fail(e as Error);
  }
}

/** 从图库选照片、视频上传到 dir（系统选择器，不需要相册权限）。 */
export async function pickPhotosAndUpload(dir: string): Promise<void> {
  try {
    const p = new photoAccessHelper.PhotoViewPicker();
    const opt = new photoAccessHelper.PhotoSelectOptions();
    opt.MIMEType = photoAccessHelper.PhotoViewMIMETypes.IMAGE_VIDEO_TYPE;
    opt.maxSelectNumber = 50;
    const r = await p.select(opt);
    await uploadAll(r.photoUris, dir);
  } catch (e) {
    app.fail(e as Error);
  }
}

/** 保存到本机：系统「另存为」选位置后流式下载。 */
export async function saveToDevice(e: Entry): Promise<void> {
  try {
    const p = new picker.DocumentViewPicker(app.context!);
    const opt = new picker.DocumentSaveOptions();
    opt.newFileNames = [e.name];
    const uris = await p.save(opt);
    if (uris.length === 0) {
      return;
    }
    app.showToast(t('download.started', e.name));
    const ok = await transfers.download(e.path, e.name, uris[0]);
    app.showToast(ok ? t('download.done', e.name) : t('download.failed', e.name), !ok);
  } catch (err) {
    app.fail(err as Error);
  }
}

export function digest(s: string): string {
  try {
    const md = cryptoFramework.createMd('SHA256');
    md.updateSync({ data: new util.TextEncoder().encodeInto(s) });
    const out = md.digestSync().data;
    let hex = '';
    for (let i = 0; i < 8; i++) {
      hex += (out[i] < 16 ? '0' : '') + out[i].toString(16);
    }
    return hex;
  } catch (e) {
    return String(Math.abs(hashCode(s)));
  }
}

function hashCode(s: string): number {
  let h = 0;
  for (let i = 0; i < s.length; i++) {
    h = (h * 31 + s.charCodeAt(i)) | 0;
  }
  return h;
}

/** 下载到缓存目录（预览、分享用），返回沙箱路径。同一路径、同一修改时间的文件已经下好就直接用。 */
export async function cacheFile(e: Entry, kind: string): Promise<string> {
  const dir = app.context!.cacheDir + '/' + kind + '/' + digest(e.path + '\u0000' + (e.mod_time ?? '') + '\u0000' + (e.size ?? 0));
  const path = dir + '/' + e.name.replace(/[\/\\]/g, '_');
  if (fileIo.accessSync(path)) {
    const st = fileIo.statSync(path);
    if (e.size === undefined || st.size === e.size) {
      return path;
    }
  }
  fileIo.mkdirSync(dir, true);
  await transfers.download(e.path, e.name, path, false);
  return path;
}

export function uriOf(path: string): string {
  return fileUri.getUriFromPath(path);
}

function utdOf(name: string): string {
  let utd = '';
  try {
    utd = uniformTypeDescriptor.getUniformDataTypeByFilenameExtension('.' + extOf(name));
  } catch (err) {
    utd = '';
  }
  return utd.length > 0 ? utd : uniformTypeDescriptor.UniformDataType.FILE;
}

/** 分享给其他应用（系统分享面板）。 */
export async function shareFile(e: Entry): Promise<void> {
  await shareFiles([e]);
}

/** 把几个文件一起交给系统分享面板（文件先下载到缓存目录；目录跳过）。手机上「拷到别的应用」走这里。 */
export async function shareFiles(items: Entry[]): Promise<void> {
  const list = items.filter((e: Entry) => !e.is_dir);
  if (list.length === 0) {
    app.showToast(t('share.noFiles'), true);
    return;
  }
  try {
    app.showToast(t('share.preparing'));
    let data: systemShare.SharedData | null = null;
    for (let i = 0; i < list.length; i++) {
      const e = list[i];
      const path = await cacheFile(e, 'share');
      const rec: systemShare.SharedRecord = { utd: utdOf(e.name), uri: uriOf(path), title: e.name };
      if (data === null) {
        data = new systemShare.SharedData(rec);
      } else {
        data.addRecord(rec);
      }
    }
    if (data === null) {
      return;
    }
    const ctl = new systemShare.ShareController(data);
    await ctl.show(app.context!, {
      previewMode: systemShare.SharePreviewMode.DEFAULT,
      selectionMode: list.length > 1 ? systemShare.SelectionMode.BATCH : systemShare.SelectionMode.SINGLE
    });
  } catch (err) {
    app.fail(err as Error);
  }
}

/** 交给系统预览（PDF、Office 文档等）。 */
export async function systemPreview(e: Entry, path: string): Promise<void> {
  const info: filePreview.PreviewInfo = { title: e.name, uri: uriOf(path), mimeType: mimeOf(e.name, e.mime) };
  await filePreview.openPreview(app.context!, info);
}

/** 把本机缓存里的文件（导出的访问链接等）用系统「另存为」保存到用户选的位置。返回是否保存了。 */
export async function saveLocalFile(path: string, name: string): Promise<boolean> {
  try {
    const p = new picker.DocumentViewPicker(app.context!);
    const opt = new picker.DocumentSaveOptions();
    opt.newFileNames = [name];
    const uris = await p.save(opt);
    if (uris.length === 0) {
      return false;
    }
    const src = fileIo.openSync(path, fileIo.OpenMode.READ_ONLY);
    const dst = fileIo.openSync(uris[0], fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC);
    try {
      const buf = new ArrayBuffer(64 * 1024);
      for (; ;) {
        const n = fileIo.readSync(src.fd, buf);
        if (n <= 0) {
          break;
        }
        fileIo.writeSync(dst.fd, buf, { length: n });
      }
    } finally {
      fileIo.closeSync(src);
      fileIo.closeSync(dst);
    }
    app.showToast(t('common.saved'));
    return true;
  } catch (err) {
    app.fail(err as Error);
    return false;
  }
}

/** 把本机缓存里的一个文件交给系统分享面板。 */
export async function shareLocalFile(path: string, name: string): Promise<void> {
  try {
    const data = new systemShare.SharedData({ utd: utdOf(name), uri: uriOf(path), title: name });
    const ctl = new systemShare.ShareController(data);
    await ctl.show(app.context!, {
      previewMode: systemShare.SharePreviewMode.DEFAULT,
      selectionMode: systemShare.SelectionMode.SINGLE
    });
  } catch (err) {
    app.fail(err as Error);
  }
}

/** 把一段文字（访问地址等）交给系统分享面板。 */
export async function shareText(text: string, title: string): Promise<void> {
  try {
    const utd = text.startsWith('https://') || text.startsWith('http://') ? uniformTypeDescriptor.UniformDataType.HYPERLINK :
      uniformTypeDescriptor.UniformDataType.PLAIN_TEXT;
    const data = new systemShare.SharedData({ utd: utd, content: text, title: title });
    const ctl = new systemShare.ShareController(data);
    await ctl.show(app.context!, {
      previewMode: systemShare.SharePreviewMode.DEFAULT,
      selectionMode: systemShare.SelectionMode.SINGLE
    });
  } catch (err) {
    app.fail(err as Error);
  }
}

/** 把字节写到缓存目录 cacheDir/<kind>/<name>，返回沙箱路径。 */
export function writeCacheFile(kind: string, name: string, body: ArrayBuffer): string {
  const dir = app.context!.cacheDir + '/' + kind;
  if (!fileIo.accessSync(dir)) {
    fileIo.mkdirSync(dir, true);
  }
  const path = dir + '/' + name.replace(/[\/\\]/g, '_');
  const f = fileIo.openSync(path, fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC);
  try {
    fileIo.writeSync(f.fd, body);
  } finally {
    fileIo.closeSync(f);
  }
  return path;
}
