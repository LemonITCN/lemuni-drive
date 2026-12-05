// 文件浏览的纯逻辑（不依赖界面，scripts/test-logic.js 有单元测试）：排序、隐藏文件与扩展名、卡片列数、
// 每个目录的视图记忆（按「存储 + 目录」即统一路径）、文件种类着色、存储缩写与品牌色、账号型存储、标签标题、
// 标签页的保存格式、剪贴板文本路径解析、同名冲突改名。
import { Entry } from './Types';

/** 卡片宽度范围（§3）。 */
export const CARD_MIN: number = 96;
export const CARD_MAX: number = 240;
export const CARD_DEFAULT: number = 140;

/** 账号型存储（spec §6、design §8）：根目录第一层是存储桶。 */
export const ACCOUNT_DRIVERS: string[] = ['cos_account', 'oss_account', 's3_account'];

export function isAccountDriver(driver: string | undefined): boolean {
  return driver !== undefined && ACCOUNT_DRIVERS.includes(driver);
}

export function clampCardSize(n: number): number {
  if (!Number.isFinite(n)) {
    return CARD_DEFAULT;
  }
  return Math.round(Math.max(CARD_MIN, Math.min(CARD_MAX, n)));
}

/** 卡片视图列数：可用宽度按「卡片宽 + 间距」放，至少 1 列（手机竖屏小卡片时至少 2 列）。 */
export function gridColumnCount(width: number, cardSize: number, gap: number): number {
  const w = Math.max(0, width);
  const n = Math.floor((w + gap) / (clampCardSize(cardSize) + gap));
  return Math.max(1, n);
}

/** 显示用的名称：不显示扩展名时去掉文件的扩展名（目录、以点开头的文件不动）。 */
export function displayName(name: string, isDir: boolean, showExt: boolean): string {
  if (showExt || isDir) {
    return name;
  }
  const i = name.lastIndexOf('.');
  if (i <= 0) {
    return name;
  }
  return name.substring(0, i);
}

export function isHidden(name: string): boolean {
  return name.startsWith('.');
}

function timeOf(s: string | undefined): number {
  if (s === undefined || s.length === 0) {
    return 0;
  }
  const v = Date.parse(s);
  return Number.isFinite(v) ? v : 0;
}

/** 文件种类（决定卡片上的类型标签与颜色、列表的「种类」列）。 */
export function fileKind(e: Entry): string {
  if (e.kind === 'storage' || e.kind === 'remote') {
    return e.kind;
  }
  if (e.is_dir) {
    return 'folder';
  }
  const n = e.name.toLowerCase();
  const i = n.lastIndexOf('.');
  const ext = i > 0 ? n.substring(i + 1) : '';
  if (ext === 'pdf') {
    return 'pdf';
  }
  if (['doc', 'docx', 'odt', 'rtf', 'pages', 'wps'].includes(ext)) {
    return 'doc';
  }
  if (['xls', 'xlsx', 'csv', 'tsv', 'ods', 'numbers', 'et'].includes(ext)) {
    return 'sheet';
  }
  if (['ppt', 'pptx', 'odp', 'key', 'dps'].includes(ext)) {
    return 'slide';
  }
  if (['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'zst', 'iso', 'dmg'].includes(ext)) {
    return 'archive';
  }
  if (['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'heic', 'heif', 'svg', 'tif', 'tiff', 'avif', 'ico', 'raw', 'dng'].includes(ext)) {
    return 'image';
  }
  if (['mp4', 'mov', 'mkv', 'avi', 'webm', 'm4v', 'flv', 'wmv', 'ts', 'm2ts', '3gp'].includes(ext)) {
    return 'video';
  }
  if (['mp3', 'flac', 'wav', 'aac', 'm4a', 'ogg', 'opus', 'ape', 'wma'].includes(ext)) {
    return 'audio';
  }
  if (['go', 'js', 'ts', 'tsx', 'jsx', 'py', 'rs', 'java', 'kt', 'swift', 'c', 'h', 'cpp', 'hpp', 'cs', 'rb', 'php', 'sh',
    'json', 'yaml', 'yml', 'toml', 'xml', 'html', 'css', 'vue', 'ets', 'sql', 'lua', 'dart', 'scala'].includes(ext)) {
    return 'code';
  }
  if (['txt', 'md', 'markdown', 'log', 'ini', 'conf', 'cfg'].includes(ext)) {
    return 'text';
  }
  return 'other';
}

/** 卡片上的类型标签文字（扩展名大写，最多 4 个字符）。 */
export function kindLabel(e: Entry): string {
  const n = e.name;
  const i = n.lastIndexOf('.');
  if (i <= 0 || i === n.length - 1) {
    return '';
  }
  return n.substring(i + 1).toUpperCase().substring(0, 4);
}

/** 文件种类的标签颜色（§3：PDF 红、文档蓝、表格绿、演示橙、压缩包琥珀、代码灰紫……）；深色下用提亮的一组。 */
export function kindColor(kind: string, dark: boolean): string {
  const light: Record<string, string> = {
    'pdf': '#D0453B', 'doc': '#2F6BD8', 'sheet': '#22914F', 'slide': '#D9692E', 'archive': '#C98A12',
    'code': '#6E6496', 'image': '#2E8FA8', 'video': '#B04A8A', 'audio': '#8A5CC7', 'text': '#5C685F', 'other': '#7A857D'
  };
  const darkSet: Record<string, string> = {
    'pdf': '#EE7268', 'doc': '#6E9CF2', 'sheet': '#52C07E', 'slide': '#F0915C', 'archive': '#E3AE45',
    'code': '#A399CC', 'image': '#5BBAD2', 'video': '#D97AB4', 'audio': '#B08DEB', 'text': '#A3ADA6', 'other': '#8F9A92'
  };
  const m = dark ? darkSet : light;
  return m[kind] ?? m['other'];
}

/** 排序：目录在前；name / time / size / kind（种类相同按名称），名称按自然顺序、不分大小写。 */
export function sortEntries(list: Entry[], key: string, desc: boolean): Entry[] {
  const d = desc ? -1 : 1;
  return list.slice().sort((a: Entry, b: Entry) => {
    if (a.is_dir !== b.is_dir) {
      return a.is_dir ? -1 : 1;
    }
    let r = 0;
    if (key === 'size') {
      r = (a.size ?? 0) - (b.size ?? 0);
    } else if (key === 'time') {
      r = timeOf(a.mod_time) - timeOf(b.mod_time);
    } else if (key === 'kind') {
      r = fileKind(a).localeCompare(fileKind(b));
    } else if (key === 'region' || key === 'storage_class' || key === 'created') {
      r = extraText(a, key).localeCompare(extraText(b, key));
    }
    if (r === 0) {
      r = a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' });
    }
    return r * d;
  });
}

/** 按「是否显示隐藏文件」过滤。 */
export function visibleEntries(list: Entry[], showHidden: boolean): Entry[] {
  if (showHidden) {
    return list;
  }
  return list.filter((e: Entry) => !isHidden(e.name));
}

/** Entry.extra 里的文字值（账号型存储的 region、storage_class、created 等），没有返回空串。 */
export function extraText(e: Entry, key: string): string {
  const x = e.extra;
  if (x === undefined || x === null) {
    return '';
  }
  const v = x[key];
  if (v === undefined || v === null) {
    return '';
  }
  return String(v);
}

/** 一个目录记住的视图：卡片 / 列表、排序、卡片大小。 */
export class ViewState {
  view: string = 'grid';
  sortKey: string = 'name';
  sortDesc: boolean = false;
  cardSize: number = CARD_DEFAULT;
}

export function newViewState(view: string, sortKey: string, sortDesc: boolean, cardSize: number): ViewState {
  const v = new ViewState();
  v.view = view === 'list' ? 'list' : 'grid';
  v.sortKey = sortKey;
  v.sortDesc = sortDesc;
  v.cardSize = clampCardSize(cardSize);
  return v;
}

/**
 * 某个目录该用的视图：自己记过的 → 最近的上级目录记过的 → 默认值。
 * 键是统一路径（第一段是存储名），所以就是按「存储 + 目录」记。
 */
export function viewStateFor(path: string, saved: Record<string, ViewState>, defaults: ViewState): ViewState {
  let p = path.length > 0 ? path : '/';
  for (; ;) {
    const v = saved[p];
    if (v !== undefined) {
      return newViewState(v.view, v.sortKey ?? 'name', v.sortDesc === true, v.cardSize ?? defaults.cardSize);
    }
    if (p === '/') {
      break;
    }
    const i = p.lastIndexOf('/');
    p = i <= 0 ? '/' : p.substring(0, i);
  }
  return newViewState(defaults.view, defaults.sortKey, defaults.sortDesc, defaults.cardSize);
}

/** 记住一个目录的视图；最多留 limit 条（超出时去掉最早的）。返回新对象。 */
export function rememberView(saved: Record<string, ViewState>, path: string, v: ViewState, limit: number): Record<string, ViewState> {
  const out: Record<string, ViewState> = {};
  const keys = Object.keys(saved).filter((k: string) => k !== path);
  const start = Math.max(0, keys.length - (limit - 1));
  for (let i = start; i < keys.length; i++) {
    out[keys[i]] = saved[keys[i]];
  }
  out[path] = newViewState(v.view, v.sortKey, v.sortDesc, v.cardSize);
  return out;
}

/** 统一路径的第一段（存储或远程服务器名）；根目录为空串。 */
export function topOf(path: string): string {
  if (path === '/' || path.length === 0) {
    return '';
  }
  const i = path.indexOf('/', 1);
  return i < 0 ? path.substring(1) : path.substring(1, i);
}

/** 路径深度（/ 为 0，/存储 为 1）。 */
export function depthOf(path: string): number {
  return path.split('/').filter((x: string) => x.length > 0).length;
}

/** 标签标题：「存储名 · 当前目录名」；在存储根目录时只有存储名；在根目录时为 rootLabel。 */
export function tabTitle(path: string, rootLabel: string): string {
  const parts = path.split('/').filter((x: string) => x.length > 0);
  if (parts.length === 0) {
    return rootLabel;
  }
  if (parts.length === 1) {
    return parts[0];
  }
  return parts[0] + ' · ' + parts[parts.length - 1];
}

/** 存储的缩写（品牌色方块上的字）：中日韩取第一个字，英文取前两个字母（两个单词时取首字母）。 */
export function abbreviation(name: string): string {
  const s = name.trim();
  if (s.length === 0) {
    return '?';
  }
  const first = s.charCodeAt(0);
  if (first >= 0x2E80) {
    return s.substring(0, 1);
  }
  const words = s.split(/[\s_\-.]+/).filter((w: string) => w.length > 0);
  if (words.length >= 2) {
    return (words[0].substring(0, 1) + words[1].substring(0, 1)).toUpperCase();
  }
  const w = words.length > 0 ? words[0] : s;
  return (w.substring(0, 1).toUpperCase() + w.substring(1, 2).toLowerCase());
}

/** 驱动的品牌色（侧栏存储卡片的方块底色）；不认识的驱动按名称散列到一组中性色。 */
export function brandColor(driver: string, name: string): string {
  const m: Record<string, string> = {
    'baidu': '#2F6BE0', 'baidu_netdisk': '#2F6BE0', 'aliyundrive': '#F27C22', 'aliyun_drive': '#F27C22',
    'cos': '#1E6FE8', 'cos_account': '#1E6FE8', 'oss': '#EF6A1E', 'oss_account': '#EF6A1E',
    's3': '#D78A14', 's3_account': '#D78A14', 'webdav': '#5A6B78', 'sftp': '#3E7C6B', 'ftp': '#6B5E8C',
    'smb': '#4B6FA8', 'local': '#2F9E57', 'lemuni': '#2F9E57', 'onedrive': '#2B78D4', 'quark': '#4F5BD5',
    '115': '#2E7BEA', 'cloud115': '#2E7BEA', 'pan123': '#3D7BF7', 'uc': '#E8643C', 'pikpak': '#3E6BF2',
    'tianyi': '#E0522E', 'google_drive': '#1E8E3E', 'thunder': '#1D86F0', 'lanzou': '#3A8EE6'
  };
  const v = m[driver];
  if (v !== undefined) {
    return v;
  }
  const palette = ['#4B6FA8', '#3E7C6B', '#8A5CC7', '#B0604A', '#5A6B78', '#2E8FA8'];
  let h = 0;
  const s = driver + name;
  for (let i = 0; i < s.length; i++) {
    h = (h * 31 + s.charCodeAt(i)) % 9973;
  }
  return palette[h % palette.length];
}

/** 剪贴板文本里的统一路径（每行一个、以 / 开头；忽略空行与普通文字）。 */
export function parsePathList(text: string): string[] {
  const out: string[] = [];
  text.split(/\r?\n/).forEach((line: string) => {
    const s = line.trim();
    if (s.length > 1 && s.startsWith('/') && !s.startsWith('//') && !out.includes(s)) {
      out.push(s.length > 1 && s.endsWith('/') ? s.substring(0, s.length - 1) : s);
    }
  });
  return out;
}

/** 保留两者：在 existing 里找一个不重名的名字（「名称 (2).ext」）。 */
export function uniqueName(name: string, existing: string[]): string {
  if (!existing.includes(name)) {
    return name;
  }
  const i = name.lastIndexOf('.');
  const base = i > 0 ? name.substring(0, i) : name;
  const ext = i > 0 ? name.substring(i) : '';
  for (let n = 2; n < 10000; n++) {
    const c = base + ' (' + n + ')' + ext;
    if (!existing.includes(c)) {
      return c;
    }
  }
  return base + ' (' + Date.now() + ')' + ext;
}

/** 一个标签页的保存格式（重开应用恢复全部标签，§4）。 */
export class SavedTab {
  paths: string[] = ['/'];
  focus: number = 0;
}

export class SavedTabs {
  tabs: SavedTab[] = [];
  active: number = 0;
}

/** 解析保存的标签页；内容不对时给一个根目录标签。 */
export function parseTabs(json: string): SavedTabs {
  const out = new SavedTabs();
  try {
    const v = JSON.parse(json) as SavedTabs;
    if (v !== null && Array.isArray(v.tabs)) {
      v.tabs.forEach((t: SavedTab) => {
        if (t !== null && Array.isArray(t.paths) && t.paths.length > 0) {
          const st = new SavedTab();
          st.paths = t.paths.slice(0, 2).map((p: string) => typeof p === 'string' && p.startsWith('/') ? p : '/');
          st.focus = t.focus === 1 && st.paths.length === 2 ? 1 : 0;
          out.tabs.push(st);
        }
      });
      out.active = typeof v.active === 'number' ? Math.max(0, Math.min(out.tabs.length - 1, v.active)) : 0;
    }
  } catch (e) {
    // 内容坏了就从一个标签开始
  }
  if (out.tabs.length === 0) {
    out.tabs.push(new SavedTab());
    out.active = 0;
  }
  return out;
}

/** 标签页拖动排序：把 from 移到 to，返回新顺序与活动标签的新位置。 */
export function moveIndex(n: number, active: number, from: number, to: number): number[] {
  const order: number[] = [];
  for (let i = 0; i < n; i++) {
    order.push(i);
  }
  if (from < 0 || from >= n || to < 0 || to >= n || from === to) {
    return order.concat([active]);
  }
  const it = order.splice(from, 1)[0];
  order.splice(to, 0, it);
  return order.concat([order.indexOf(active)]);
}
