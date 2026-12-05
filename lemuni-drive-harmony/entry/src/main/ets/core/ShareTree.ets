// 打开别人分享的网盘链接（docs/spec.md §8.4）：接口数据类型、提取码识别、带勾选框的目录树（纯逻辑，单元测试覆盖）。
// 接口：POST /shares/parse {text} → {links}；POST /shares/inspect {...} → 一页条目；POST /shares/save {...} → {task}。

/** /shares/parse 返回的一个链接。 */
export interface ShareLinkRef {
  provider: string;
  provider_name?: string;
  supported: boolean;
  url: string;
  id?: string;
  has_password?: boolean;
  sub_path?: string;
}

export interface ShareParseResult {
  links?: ShareLinkRef[];
}

export interface ShareInfoBody {
  title?: string;
  owner?: string;
  created?: string | null;
  expires?: string | null;
  /** 网盘没给时为 -1 */
  file_count?: number;
  total_size?: number;
}

/** 分享里的一个条目（分享内路径，以 / 开头）。 */
export interface ShareItem {
  path: string;
  name: string;
  is_dir: boolean;
  /** 目录为 -1（未知） */
  size?: number;
  mod_time?: string;
  hashes?: Record<string, string>;
  id?: string;
  thumb?: string;
}

export interface ShareStats {
  files?: number;
  dirs?: number;
  size?: number;
}

export interface ShareInspectResult {
  provider: string;
  provider_name?: string;
  link?: string;
  info?: ShareInfoBody;
  path?: string;
  entries?: ShareItem[];
  next_cursor?: string;
  truncated?: boolean;
  stats?: ShareStats;
  /** 存储名或 anonymous */
  opened_via?: string;
  /** 调用者能直接转存的同网盘存储 */
  can_save_to?: string[];
}

/** POST /shares/inspect 的请求体（空值不发）。 */
export class InspectBody {
  text: string;
  password?: string;
  index?: number;
  path?: string;
  cursor?: string;
  depth?: number;
  max_entries?: number;
  via_storage?: string;

  constructor(text: string, password: string, index: number, path: string, cursor: string, viaStorage: string) {
    this.text = text;
    if (password.length > 0) {
      this.password = password;
    }
    if (index >= 0) {
      this.index = index;
    }
    if (path.length > 0 && path !== '/') {
      this.path = path;
    }
    if (cursor.length > 0) {
      this.cursor = cursor;
    }
    this.depth = 1;
    this.max_entries = PAGE_SIZE;
    if (viaStorage.length > 0 && viaStorage !== 'anonymous') {
      this.via_storage = viaStorage;
    }
  }
}

/** POST /shares/save 的请求体。 */
export class SaveBody {
  text: string;
  password?: string;
  index?: number;
  paths?: string[];
  all?: boolean;
  target: string;
  conflict?: string;
  via_storage?: string;

  constructor(text: string, password: string, index: number, all: boolean, paths: string[], target: string, conflict: string,
    viaStorage: string) {
    this.text = text;
    if (password.length > 0) {
      this.password = password;
    }
    if (index >= 0) {
      this.index = index;
    }
    if (all) {
      this.all = true;
    } else {
      this.paths = paths;
    }
    this.target = target;
    if (conflict.length > 0 && conflict !== 'rename') {
      this.conflict = conflict;
    }
    if (viaStorage.length > 0) {
      this.via_storage = viaStorage;
    }
  }
}

/** 每次读取的条目上限（「加载更多」续读）。 */
export const PAGE_SIZE: number = 200;

/** 冲突策略（spec §8.4：rename 默认 / skip / overwrite / error）。 */
export const CONFLICTS: string[] = ['rename', 'skip', 'overwrite', 'error'];

/** 第一个可支持的链接（与内核「只处理第一个可支持的」一致）；没有可支持的返回 -1。 */
export function firstSupported(links: ShareLinkRef[]): number {
  for (let i = 0; i < links.length; i++) {
    if (links[i].supported) {
      return i;
    }
  }
  return -1;
}

const PW_KEYS: string = '(?:提取码|访问码|密码|提取|code|pwd|password|passcode)';

/**
 * 在文本里找提取码（只用于在输入框里预填，内核仍按自己的规则识别）：先看地址参数 pwd / password / passcode，
 * 再看「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字。找不到返回空串。
 */
export function extractSharePassword(text: string): string {
  const q = new RegExp('[?&#](?:pwd|password|passcode)=([A-Za-z0-9]{4,8})(?![A-Za-z0-9])', 'i').exec(text);
  if (q !== null) {
    return q[1];
  }
  const m = new RegExp(PW_KEYS + '\\s*[:：=]?\\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])', 'i').exec(text);
  if (m !== null) {
    return m[1];
  }
  return '';
}

/** 文本里是否像有网址（粘贴时先在本地粗判，再调 /shares/parse）。 */
export function mayContainLink(text: string): boolean {
  return /(https?:\/\/|[a-z0-9-]+\.[a-z]{2,}\/)/i.test(text);
}

export function parentOf(p: string): string {
  if (p === '/' || p.length === 0) {
    return '/';
  }
  const s = p.endsWith('/') ? p.substring(0, p.length - 1) : p;
  const i = s.lastIndexOf('/');
  return i <= 0 ? '/' : s.substring(0, i);
}

/** p 是否在 dir 之下（不含 dir 本身）。 */
export function isUnder(p: string, dir: string): boolean {
  if (dir === '/') {
    return p !== '/' && p.startsWith('/');
  }
  return p.startsWith(dir + '/');
}

/** 目录树里的一个节点。 */
export class TreeNode {
  path: string;
  item: ShareItem | null;
  children: string[] = [];
  /** 读过第一页 */
  loaded: boolean = false;
  /** 续读游标（空表示没有更多） */
  next: string = '';
  expanded: boolean = false;
  loading: boolean = false;
  error: string = '';

  constructor(path: string, item: ShareItem | null) {
    this.path = path;
    this.item = item;
  }

  get isDir(): boolean {
    return this.item === null || this.item.is_dir;
  }

  /** 子项全部读完（勾选时才能把「整个目录」拆成逐项） */
  get complete(): boolean {
    return this.loaded && this.next.length === 0;
  }
}

/** 勾选状态。 */
export enum Check {
  OFF = 0,
  PARTIAL = 1,
  ON = 2
}

/** 界面上的一行（快照，每次变化重新生成）。kind：item 条目 / more 加载更多 / loading 读取中 / error 读取失败。 */
export class TreeRow {
  kind: string = 'item';
  key: string = '';
  path: string = '';
  depth: number = 0;
  item: ShareItem | null = null;
  check: Check = Check.OFF;
  expanded: boolean = false;
  /** 能否改勾选（被整体勾选的上级还没读完时不能单独取消） */
  toggleable: boolean = true;
  error: string = '';
}

/** 已选汇总：items 为勾选的顶层条目数；files / bytes 为能算出的文件数与大小；exact 为 false 时还有没读到的目录。 */
export class Selection {
  items: number = 0;
  files: number = 0;
  bytes: number = 0;
  exact: boolean = true;
}

class Count {
  files: number = 0;
  bytes: number = 0;
  exact: boolean = true;
}

/**
 * 分享的目录树：逐级展开、按需加载、分页续读；勾选按「整个条目」记录（勾了目录就是整个目录，里面的条目不再单列），
 * 子项全部勾上且该目录已读完时自动合并为整个目录。全选时转存请求用 all: true。
 */
export class ShareTree {
  root: string = '/';
  nodes: Map<string, TreeNode> = new Map<string, TreeNode>();
  /** 勾选的条目（互不包含） */
  selected: string[] = [];
  /** 网盘给出的整个分享的文件数与大小（-1 未知） */
  totalFiles: number = -1;
  totalSize: number = -1;

  constructor(root: string = '/') {
    this.reset(root);
  }

  reset(root: string): void {
    this.root = root.length > 0 ? root : '/';
    this.nodes = new Map<string, TreeNode>();
    this.nodes.set(this.root, new TreeNode(this.root, null));
    this.selected = [];
  }

  node(p: string): TreeNode | undefined {
    return this.nodes.get(p);
  }

  /** 收到目录 dir 的一页（append 为续读）。 */
  setPage(dir: string, items: ShareItem[], next: string, append: boolean): void {
    let n = this.nodes.get(dir);
    if (n === undefined) {
      n = new TreeNode(dir, null);
      this.nodes.set(dir, n);
    }
    if (!append) {
      n.children = [];
    }
    for (let i = 0; i < items.length; i++) {
      const it = items[i];
      if (n.children.includes(it.path)) {
        continue;
      }
      n.children.push(it.path);
      const old = this.nodes.get(it.path);
      if (old !== undefined) {
        old.item = it;
      } else {
        this.nodes.set(it.path, new TreeNode(it.path, it));
      }
    }
    n.loaded = true;
    n.loading = false;
    n.error = '';
    n.next = next;
    // 父目录已整体勾选时子项自然是选中；子项全选后合并
    this.mergeUp(dir);
  }

  /** 当前是否被勾上（自身或某个上级被勾选）。 */
  isOn(p: string): boolean {
    for (let i = 0; i < this.selected.length; i++) {
      const s = this.selected[i];
      if (s === p || isUnder(p, s)) {
        return true;
      }
    }
    return false;
  }

  check(p: string): Check {
    if (this.isOn(p)) {
      return Check.ON;
    }
    for (let i = 0; i < this.selected.length; i++) {
      if (isUnder(this.selected[i], p)) {
        return Check.PARTIAL;
      }
    }
    return Check.OFF;
  }

  /** 被勾选的最近上级（或自身）；没有时为空串。 */
  private selectedAncestor(p: string): string {
    for (let i = 0; i < this.selected.length; i++) {
      const s = this.selected[i];
      if (s === p || isUnder(p, s)) {
        return s;
      }
    }
    return '';
  }

  /** 能否改这一项的勾选：继承自上级勾选时，从上级到它之间的目录都要已读完。 */
  canToggle(p: string): boolean {
    const a = this.selectedAncestor(p);
    if (a.length === 0 || a === p) {
      return true;
    }
    let cur = parentOf(p);
    for (; ;) {
      const n = this.nodes.get(cur);
      if (n === undefined || !n.complete) {
        return false;
      }
      if (cur === a || cur === this.root) {
        return true;
      }
      cur = parentOf(cur);
    }
  }

  /** 切换勾选；不能切换时返回 false（界面提示先读完该目录）。 */
  toggle(p: string): boolean {
    if (this.isOn(p)) {
      const a = this.selectedAncestor(p);
      if (a === p) {
        this.selected = this.selected.filter((s: string) => s !== p);
        return true;
      }
      if (!this.canToggle(p)) {
        return false;
      }
      // 从勾选的上级往下逐级拆开：每一级换成它的子项，直到 p 的父目录，最后去掉 p
      const chain: string[] = [];
      let cur = parentOf(p);
      while (cur !== a && cur !== '/') {
        chain.unshift(cur);
        cur = parentOf(cur);
      }
      chain.unshift(a);
      let sel = this.selected.filter((s: string) => s !== a);
      for (let i = 0; i < chain.length; i++) {
        const n = this.nodes.get(chain[i]);
        const keep = i + 1 < chain.length ? chain[i + 1] : p;
        if (n !== undefined) {
          n.children.forEach((c: string) => {
            if (c !== keep) {
              sel.push(c);
            }
          });
        }
      }
      this.selected = sel;
      return true;
    }
    // 勾上：去掉它下面已勾的，再看能否与兄弟合并成父目录
    const sel = this.selected.filter((s: string) => !isUnder(s, p));
    sel.push(p);
    this.selected = sel;
    this.mergeUp(parentOf(p));
    return true;
  }

  /** dir 已读完且子项全部勾上时，换成整个 dir，并继续往上合并。 */
  private mergeUp(dir: string): void {
    let cur = dir;
    for (; ;) {
      const n = this.nodes.get(cur);
      if (n === undefined || !n.complete || n.children.length === 0) {
        return;
      }
      if (this.isOn(cur)) {
        return;
      }
      const all = n.children.every((c: string) => this.selected.includes(c));
      if (!all) {
        return;
      }
      this.selected = this.selected.filter((s: string) => !isUnder(s, cur));
      this.selected.push(cur);
      if (cur === this.root) {
        return;
      }
      cur = parentOf(cur);
    }
  }

  selectAll(): void {
    this.selected = [this.root];
  }

  clear(): void {
    this.selected = [];
  }

  get allSelected(): boolean {
    return this.selected.includes(this.root);
  }

  /** 转存请求里的 paths（全选时用 all，不用它）。 */
  selectedPaths(): string[] {
    return this.selected.slice().sort();
  }

  private count(p: string, out: Count): void {
    const n = this.nodes.get(p);
    if (n === undefined) {
      out.exact = false;
      return;
    }
    if (!n.isDir) {
      out.files += 1;
      out.bytes += Math.max(0, n.item?.size ?? 0);
      return;
    }
    if (p === this.root && this.totalFiles >= 0 && this.totalSize >= 0) {
      out.files += this.totalFiles;
      out.bytes += this.totalSize;
      return;
    }
    if (!n.complete) {
      out.exact = false;
    }
    n.children.forEach((c: string) => this.count(c, out));
  }

  summary(): Selection {
    const s = new Selection();
    s.items = this.allSelected ? this.nodes.get(this.root)?.children.length ?? 0 : this.selected.length;
    const c = new Count();
    this.selected.forEach((p: string) => this.count(p, c));
    s.files = c.files;
    s.bytes = c.bytes;
    s.exact = c.exact;
    return s;
  }

  /** 可见的行：根的子项，展开的目录接着它的子项、读取中 / 失败 / 加载更多。 */
  rows(): TreeRow[] {
    const out: TreeRow[] = [];
    this.walk(this.root, 0, out);
    return out;
  }

  private walk(dir: string, depth: number, out: TreeRow[]): void {
    const n = this.nodes.get(dir);
    if (n === undefined) {
      return;
    }
    n.children.forEach((c: string) => {
      const cn = this.nodes.get(c);
      if (cn === undefined) {
        return;
      }
      const r = new TreeRow();
      r.kind = 'item';
      r.path = c;
      r.depth = depth;
      r.item = cn.item;
      r.check = this.check(c);
      r.expanded = cn.expanded;
      r.toggleable = this.canToggle(c);
      r.key = 'i' + c + ':' + r.check + ':' + (cn.expanded ? 1 : 0) + ':' + (r.toggleable ? 1 : 0);
      out.push(r);
      if (cn.isDir && cn.expanded) {
        this.walk(c, depth + 1, out);
      }
    });
    if (n.loading) {
      out.push(this.extra('loading', dir, depth, ''));
    } else if (n.error.length > 0) {
      out.push(this.extra('error', dir, depth, n.error));
    } else if (n.next.length > 0) {
      out.push(this.extra('more', dir, depth, ''));
    } else if (n.loaded && n.children.length === 0 && dir !== this.root) {
      out.push(this.extra('empty', dir, depth, ''));
    }
  }

  private extra(kind: string, dir: string, depth: number, err: string): TreeRow {
    const r = new TreeRow();
    r.kind = kind;
    r.path = dir;
    r.depth = depth;
    r.error = err;
    r.key = kind + ':' + dir + ':' + err;
    return r;
  }
}
