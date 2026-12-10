import { app, MenuItem, PageId } from '../model/AppModel';
import { api, errText, itemsOf } from '../core/Api';
import { formatFullTime, formatTime } from '../core/Format';
import { t } from '../core/I18n';
import { McpToken, PathGrant, ServerStatus, StorageInfo, TokenCreated } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { Badge2, Btn, BtnKind, EmptyState, Field2, IconBtn, Note, PageHeader, SegOption, Segmented, SwitchRow
} from '../components/Controls';
import { SheetFrame } from '../components/Sheet';

const PERMS: string[] = ['read', 'write', 'delete', 'manage'];

class Grant {
  path: string;
  perm: string;

  constructor(path: string, perm: string) {
    this.path = path;
    this.perm = perm;
  }
}

class Scope {
  storages: Grant[] = [];
  host_paths: Grant[] = [];
  manage: boolean = false;
  purge: boolean = false;
}

class CreateBody {
  name: string = '';
  note?: string;
  scope: Scope = new Scope();
  expires_at?: string;
  never_expire?: boolean;
}

@ObservedV2
class GrantRow {
  id: number;
  @Trace path: string;
  @Trace perm: string;

  constructor(id: number, path: string, perm: string) {
    this.id = id;
    this.path = path;
    this.perm = perm;
  }
}

function permName(p: Object): string {
  if (typeof p === 'number') {
    const i = p as number;
    return i >= 1 && i <= 4 ? PERMS[i - 1] : 'none';
  }
  return String(p);
}

/** 授权路径规范化：/ 开头、去掉结尾的 /、不含 .. 与空段。不合法返回空串。 */
function normPath(p: string): string {
  let s = p.trim();
  if (s.length === 0) {
    return '';
  }
  if (!s.startsWith('/')) {
    s = '/' + s;
  }
  while (s.length > 1 && s.endsWith('/')) {
    s = s.substring(0, s.length - 1);
  }
  const parts = s.split('/').slice(1);
  if (s !== '/' && parts.some((x: string) => x.length === 0 || x === '.' || x === '..')) {
    return '';
  }
  return s;
}

/**
 * MCP 令牌（spec §13.3）：新建（名称、备注、按存储路径授权 read / write / delete / manage、存储管理与永久删除、有效期）、
 * 令牌只显示一次并给出 AI 客户端接入配置；吊销。手机上没有本机文件桥，所以不提供本机路径授权。
 * AI 客户端经 Web 端的 /mcp 访问本机（需要先在「Web 端」里打开）。
 */
@ComponentV2
export struct TokensView {
  @Local items: McpToken[] = [];
  @Local loading: boolean = false;
  @Local error: string = '';
  @Local server: ServerStatus | null = null;
  @Local formOpen: boolean = false;
  @Local fName: string = '';
  @Local fNote: string = '';
  @Local fExpires: string = '90';
  @Local fGrants: GrantRow[] = [];
  @Local fManage: boolean = false;
  @Local fPurge: boolean = false;
  @Local fErr: string = '';
  @Local busy: boolean = false;
  @Local created: TokenCreated | null = null;
  @Local snippet: string = 'claude-code';
  private seq: number = 0;

  aboutToAppear(): void {
    this.load();
    app.backHandlers.set(PageId.TOKENS, () => {
      if (this.formOpen) {
        this.closeForm();
        return true;
      }
      return false;
    });
  }

  aboutToDisappear(): void {
    app.backHandlers.delete(PageId.TOKENS);
    this.created = null;
  }

  private async load(): Promise<void> {
    this.loading = this.items.length === 0;
    this.error = '';
    try {
      this.items = itemsOf<McpToken>(await api.get<Object>('/me/tokens'));
    } catch (e) {
      this.error = errText(e as Error);
    } finally {
      this.loading = false;
    }
    try {
      this.server = await api.get<ServerStatus>('/server');
    } catch (e) {
      this.server = null;
    }
  }

  private mcpURL(): string {
    const s = this.server;
    if (s === null) {
      return '';
    }
    if ((s.public_url ?? '').length > 0) {
      return (s.public_url ?? '').replace(/\/+$/, '') + '/mcp';
    }
    if (app.managing !== null) {
      return app.managing.url.replace(/\/+$/, '') + '/mcp';
    }
    return 'http://' + (s.listen ?? '127.0.0.1:7800') + '/mcp';
  }

  private openForm(): void {
    this.fName = '';
    this.fNote = '';
    this.fExpires = '90';
    this.fGrants = [new GrantRow(++this.seq, '/', 'read')];
    this.fManage = false;
    this.fPurge = false;
    this.fErr = '';
    this.created = null;
    this.formOpen = true;
  }

  private closeForm(): void {
    this.formOpen = false;
    // 令牌明文只在内存里停留到关闭面板
    this.created = null;
  }

  private async create(): Promise<void> {
    this.fErr = '';
    if (this.fName.trim().length === 0) {
      this.fErr = t('tokens.errName');
      return;
    }
    const grants: Grant[] = [];
    for (let i = 0; i < this.fGrants.length; i++) {
      const g = this.fGrants[i];
      if (g.path.trim().length === 0) {
        continue;
      }
      const p = normPath(g.path);
      if (p.length === 0) {
        this.fErr = t('tokens.errPath', g.path);
        return;
      }
      grants.push(new Grant(p, g.perm));
    }
    if (grants.length === 0) {
      this.fErr = t('tokens.errEmpty');
      return;
    }
    const b = new CreateBody();
    b.name = this.fName.trim();
    if (this.fNote.trim().length > 0) {
      b.note = this.fNote.trim();
    }
    b.scope.storages = grants;
    b.scope.manage = this.fManage;
    b.scope.purge = this.fPurge;
    if (this.fExpires === 'never') {
      b.never_expire = true;
    } else {
      b.expires_at = new Date(Date.now() + Number(this.fExpires) * 86400000).toISOString();
    }
    this.busy = true;
    try {
      this.created = await api.post<TokenCreated>('/me/tokens', b);
      this.snippet = 'claude-code';
      await this.load();
    } catch (e) {
      this.fErr = errText(e as Error);
    } finally {
      this.busy = false;
    }
  }

  private async revoke(tk: McpToken): Promise<void> {
    const ok = await app.confirm(t('tokens.revokeTitle'), t('tokens.revokeMsg', tk.name), t('tokens.revoke'), true);
    if (!ok) {
      return;
    }
    try {
      await api.del('/me/tokens/' + tk.id);
      await this.load();
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private expires(tk: McpToken): string {
    const e = tk.expires_at ?? tk.expires ?? '';
    return e.length === 0 || e.startsWith('0001-') ? '' : e;
  }

  private expired(tk: McpToken): boolean {
    const e = this.expires(tk);
    return e.length > 0 && new Date(e).getTime() < Date.now();
  }

  private scopeSummary(tk: McpToken): string {
    const s = tk.scope;
    if (s === undefined) {
      return '';
    }
    const parts: string[] = (s.storages ?? []).map((g: PathGrant) => g.path + ' ' + t('perm.' + permName(g.perm)));
    if ((s.host_paths ?? []).length > 0) {
      parts.push(t('tokens.hostN', (s.host_paths ?? []).length));
    }
    if (s.manage === true) {
      parts.push(t('tokens.manage'));
    }
    if (s.purge === true) {
      parts.push(t('tokens.purge'));
    }
    return parts.join('  ·  ');
  }

  private snippetText(): string {
    const c = this.created;
    if (c === null) {
      return '';
    }
    const token = c.token ?? '';
    const url = this.mcpURL();
    const auth = 'Bearer ' + token;
    if (this.snippet === 'claude-code') {
      return 'claude mcp add --transport http lemuni-drive ' + url + ' --header ' + JSON.stringify('Authorization: ' + auth);
    }
    if (this.snippet === 'cursor') {
      return '{\n  "mcpServers": {\n    "lemuni-drive": {\n      "url": ' + JSON.stringify(url) +
        ',\n      "headers": { "Authorization": ' + JSON.stringify(auth) + ' }\n    }\n  }\n}';
    }
    return '[mcp_servers.lemuni-drive]\nurl = ' + JSON.stringify(url) + '\nbearer_token_env_var = "LEMUNI_DRIVE_TOKEN"\n\n' +
      t('tokens.codexEnv') + '\n# export LEMUNI_DRIVE_TOKEN=' + JSON.stringify(token);
  }

  private pickPath(row: GrantRow): void {
    const items: MenuItem[] = [new MenuItem(t('tokens.allStorages'), Icons.globe, () => {
      row.path = '/';
    })];
    app.storages.forEach((s: StorageInfo) => {
      items.push(new MenuItem('/' + s.name, Icons.drive, () => {
        row.path = '/' + s.name;
      }));
    });
    app.showMenu(t('tokens.pickPath'), items);
  }

  private pickPerm(row: GrantRow): void {
    app.showMenu(t('tokens.perm'), PERMS.map((p: string) => new MenuItem(t('perm.' + p), row.perm === p ? Icons.check : '', () => {
      row.perm = p;
    })));
  }

  @Builder
  row(tk: McpToken) {
    Row({ space: 12 }) {
      Icon({ d: Icons.key, iconSize: 22, color: this.expired(tk) ? theme.c.text3 : theme.c.accent })
      Column({ space: 3 }) {
        Row({ space: 6 }) {
          Text(tk.name).fontSize(Type.body).fontWeight(FontWeight.Medium).fontColor(theme.c.text).maxLines(1)
          if ((tk.prefix ?? tk.token_hint ?? '').length > 0) {
            Text((tk.prefix ?? tk.token_hint ?? '') + '…').fontSize(Type.caption).fontFamily(Type.mono).fontColor(theme.c.text3)
          }
          if (this.expired(tk)) {
            Badge2({ text: t('tokens.expired'), color: theme.c.danger })
          }
        }
        Text(this.scopeSummary(tk)).fontSize(Type.caption).fontColor(theme.c.text2).maxLines(2)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        Text(t('tokens.expires') + ' ' + (this.expires(tk).length > 0 ? formatFullTime(this.expires(tk)) : t('tokens.never')) +
          '  ·  ' + t('tokens.lastUsed') + ' ' + ((tk.last_used ?? '').length > 0 && !(tk.last_used ?? '').startsWith('0001-') ?
          formatTime(tk.last_used) : t('tokens.notUsed')))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .maxLines(2)
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      IconBtn({ icon: Icons.trash, color: theme.c.danger, label: t('tokens.revoke'), onTap: () => this.revoke(tk) })
    }
    .width('100%')
    .padding({ left: 16, right: 4, top: 12, bottom: 12 })
    .backgroundColor(theme.c.surface)
  }

  @Builder
  actions() {
    IconBtn({ icon: Icons.plus, label: t('tokens.create'), onTap: () => this.openForm() })
  }

  @Builder
  grantRow(g: GrantRow) {
    Row({ space: 8 }) {
      TextInput({ text: g.path, placeholder: '/' })
        .fontSize(Type.subhead)
        .fontFamily(Type.mono)
        .fontColor(theme.c.text)
        .backgroundColor(theme.c.soft)
        .borderRadius(8)
        .height(38)
        .layoutWeight(1)
        .onChange((v: string) => {
          g.path = v;
        })
      IconBtn({ icon: Icons.drive, label: t('tokens.pickPath'), onTap: () => this.pickPath(g) })
      Row({ space: 4 }) {
        Text(t('perm.' + g.perm)).fontSize(Type.footnote).fontColor(theme.c.text)
        Icon({ d: Icons.chevronDown, iconSize: 13, color: theme.c.text3, weight: 2 })
      }
      .height(38)
      .padding({ left: 10, right: 8 })
      .borderRadius(8)
      .backgroundColor(theme.c.soft)
      .onClick(() => this.pickPerm(g))
      IconBtn({ icon: Icons.minus, label: t('common.delete'), onTap: () => {
        this.fGrants = this.fGrants.filter((x: GrantRow) => x.id !== g.id);
      } })
    }
    .width('100%')
  }

  @Builder
  formBody() {
    if (this.created !== null) {
      Column({ space: 14 }) {
        Note({ text: t('tokens.onlyOnce'), tone: 'warning' })
        Column({ space: 10 }) {
          Row({ space: 6 }) {
            Text(this.created.token ?? '').fontSize(Type.footnote).fontFamily(Type.mono).fontColor(theme.c.text)
              .wordBreak(WordBreak.BREAK_ALL).layoutWeight(1).copyOption(CopyOptions.LocalDevice)
            IconBtn({ icon: Icons.copy, label: t('common.copy'), onTap: () => app.copy(this.created?.token ?? '') })
          }
          .width('100%')
        }
        .tokCard()
        Text(t('tokens.connect')).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
        Column({ space: 10 }) {
          Segmented({
            options: [new SegOption('claude-code', 'Claude Code'), new SegOption('cursor', 'Cursor'), new SegOption('codex', 'Codex')],
            selected: this.snippet,
            onSelect: (v: string) => {
              this.snippet = v;
            }
          })
          Text(this.snippetText()).fontSize(Type.caption).fontFamily(Type.mono).fontColor(theme.c.text)
            .wordBreak(WordBreak.BREAK_ALL).copyOption(CopyOptions.LocalDevice)
            .width('100%').padding(10).borderRadius(8).backgroundColor(theme.c.soft)
          Btn({ label: t('common.copy'), icon: Icons.copy, small: true, onTap: () => app.copy(this.snippetText()) })
          if (this.server === null || this.server.running !== true) {
            Note({ text: t('tokens.serverOff'), tone: 'warning' })
          }
        }
        .tokCard()
      }
      .width('100%')
    } else {
      Column({ space: 14 }) {
        Column({ space: 16 }) {
          Field2({ label: t('tokens.name'), value: this.fName, required: true, placeholder: 'Claude Code',
            onChange: (v: string) => {
              this.fName = v;
            } })
          Field2({ label: t('tokens.note'), value: this.fNote, onChange: (v: string) => {
            this.fNote = v;
          } })
          Text(t('tokens.expires')).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
          Segmented({
            options: [new SegOption('30', t('tokens.d30')), new SegOption('90', t('tokens.d90')), new SegOption('365', t('tokens.d365')),
              new SegOption('never', t('tokens.never'))],
            selected: this.fExpires,
            onSelect: (v: string) => {
              this.fExpires = v;
            }
          })
        }
        .tokCard()
        Text(t('tokens.storages')).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
        Column({ space: 10 }) {
          ForEach(this.fGrants, (g: GrantRow) => {
            this.grantRow(g)
          }, (g: GrantRow) => String(g.id))
          Btn({ label: t('tokens.addPath'), icon: Icons.plus, small: true, onTap: () => {
            this.fGrants = this.fGrants.concat([new GrantRow(++this.seq, '', 'read')]);
          } })
          Text(t('tokens.storagesHelp')).fontSize(Type.caption).fontColor(theme.c.text3)
        }
        .tokCard()
        Column({ space: 4 }) {
          SwitchRow({ label: t('tokens.manage'), help: t('tokens.manageHelp'), value: this.fManage, onChange: (v: boolean) => {
            this.fManage = v;
          } })
          SwitchRow({ label: t('tokens.purge'), help: t('tokens.purgeHelp'), value: this.fPurge, onChange: (v: boolean) => {
            this.fPurge = v;
          } })
        }
        .tokCard()
        if (this.fErr.length > 0) {
          Note({ text: this.fErr, tone: 'danger' })
        }
      }
      .width('100%')
      .alignItems(HorizontalAlign.Start)
    }
  }

  @Builder
  formFooter() {
    Row({ space: 10 }) {
      Blank()
      if (this.created !== null) {
        Btn({ label: t('common.done'), kind: BtnKind.PRIMARY, onTap: () => this.closeForm() })
      } else {
        Btn({ label: t('common.cancel'), onTap: () => this.closeForm() })
        Btn({ label: t('tokens.create'), kind: BtnKind.PRIMARY, busy: this.busy, onTap: () => this.create() })
      }
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 10, bottom: 14 })
    .border({ width: { top: 0.5 }, color: theme.c.border })
  }

  build() {
    Stack() {
      Column() {
        PageHeader({
          title: t('nav.tokens'),
          subtitle: this.mcpURL().length > 0 ? t('tokens.endpoint', this.mcpURL()) : '',
          showBack: !app.wide && app.fromMore,
          onBack: () => app.go(PageId.SETTINGS_HOME),
          actions: (): void => this.actions()
        })
        if (this.loading) {
          Column() {
            LoadingProgress().width(32).height(32).color(theme.c.text3)
          }
          .layoutWeight(1)
          .justifyContent(FlexAlign.Center)
        } else if (this.error.length > 0) {
          EmptyState({ icon: Icons.warning, title: t('tokens.loadFailed'), message: this.error, danger: true,
            action: t('common.retry'), onAction: () => this.load() })
        } else if (this.items.length === 0) {
          EmptyState({ icon: Icons.ai, title: t('tokens.empty'), message: t('tokens.emptyHint'), action: t('tokens.create'),
            onAction: () => this.openForm() })
        } else {
          List() {
            ForEach(this.items, (tk: McpToken) => {
              ListItem() {
                this.row(tk)
              }
            }, (tk: McpToken) => String(tk.id))
          }
          .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 50 })
          .layoutWeight(1)
        }
      }
      .width('100%')
      .height('100%')
      if (this.formOpen) {
        SheetFrame({
          title: this.created !== null ? t('tokens.createdTitle') : t('tokens.createTitle'),
          onClose: () => this.closeForm(),
          body: (): void => this.formBody(),
          footer: (): void => this.formFooter()
        })
      }
    }
    .width('100%')
    .height('100%')
  }
}

@Extend(Column)
function tokCard() {
  .width('100%')
  .padding(16)
  .borderRadius(12)
  .backgroundColor(theme.c.surface)
  .alignItems(HorizontalAlign.Start)
}
