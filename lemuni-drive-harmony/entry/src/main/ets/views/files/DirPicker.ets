import { app } from '../../model/AppModel';
import { api, errText, q } from '../../core/Api';
import { Crumb, crumbs, joinPath, parentPath, validFileName } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry, EntryPage } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, EmptyState, IconBtn } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';

class MkdirBody {
  path: string;

  constructor(path: string) {
    this.path = path;
  }
}

/** 选择目标目录（复制 / 移动）。只列目录；根目录不能作为目标。 */
@ComponentV2
export struct DirPicker {
  @Param @Require title: string;
  @Param start: string = '/';
  @Event onPick: (dir: string) => void = () => {};
  @Event onClose: () => void = () => {};
  @Local path: string = '/';
  @Local dirs: Entry[] = [];
  @Local loading: boolean = false;
  @Local error: string = '';
  private seq: number = 0;

  aboutToAppear(): void {
    this.open(this.start);
  }

  private async open(p: string): Promise<void> {
    this.path = p;
    const gen = ++this.seq;
    this.loading = true;
    this.error = '';
    this.dirs = [];
    try {
      const r = await api.get<EntryPage>('/fs/list?' + q().add('path', p).add('limit', 1000).toString());
      if (gen === this.seq) {
        this.dirs = (r.items ?? []).filter((e: Entry) => e.is_dir || e.kind === 'storage' || e.kind === 'remote')
          .sort((a: Entry, b: Entry) => a.name.localeCompare(b.name));
      }
    } catch (e) {
      if (gen === this.seq) {
        this.error = errText(e as Error);
      }
    } finally {
      if (gen === this.seq) {
        this.loading = false;
      }
    }
  }

  private async mkdir(): Promise<void> {
    const name = await app.prompt(t('files.newFolder'), '', t('files.folderName'), t('common.create'));
    if (name === null || !validFileName(name.trim())) {
      return;
    }
    try {
      await api.post<Entry>('/fs/mkdir', new MkdirBody(joinPath(this.path, name.trim())));
      await this.open(joinPath(this.path, name.trim()));
    } catch (e) {
      app.fail(e as Error);
    }
  }

  @Builder
  body() {
    Column() {
      Scroll() {
        Row({ space: 2 }) {
          ForEach(crumbs(this.path), (c: Crumb, i: number) => {
            if (i > 0) {
              Icon({ d: Icons.chevronRight, iconSize: 13, color: theme.c.text3, weight: 2 })
            }
            Text(i === 0 ? t('files.storages') : c.name)
              .fontSize(Type.footnote)
              .fontColor(c.path === this.path ? theme.c.text : theme.c.accent)
              .padding({ left: 6, right: 6, top: 4, bottom: 4 })
              .onClick(() => this.open(c.path))
          }, (c: Crumb) => c.path)
        }
        .padding({ left: 12, right: 12 })
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Off)
      .width('100%')
      .height(40)
      .align(Alignment.Start)
      if (this.loading) {
        Column() {
          LoadingProgress().width(28).height(28).color(theme.c.text3)
        }
        .layoutWeight(1)
        .justifyContent(FlexAlign.Center)
      } else if (this.error.length > 0) {
        EmptyState({ icon: Icons.warning, title: t('files.loadFailed'), message: this.error, danger: true,
          action: t('common.retry'), onAction: () => this.open(this.path) })
      } else if (this.dirs.length === 0) {
        EmptyState({ icon: Icons.folder, title: t('picker.noFolders') })
      } else {
        List() {
          ForEach(this.dirs, (e: Entry) => {
            ListItem() {
              Row({ space: 12 }) {
                Icon({ d: e.kind === 'storage' ? Icons.drive : (e.kind === 'remote' ? Icons.server : Icons.folder), iconSize: 24,
                  color: theme.c.folder, weight: 1.5 })
                Text(e.name).fontSize(Type.body).fontColor(theme.c.text).maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis }).layoutWeight(1)
                Icon({ d: Icons.chevronRight, iconSize: 15, color: theme.c.text3, weight: 2 })
              }
              .width('100%')
              .height(54)
              .padding({ left: 16, right: 14 })
              .backgroundColor(theme.c.surface)
              .onClick(() => this.open(e.path))
            }
          }, (e: Entry) => e.path)
        }
        .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 52 })
        .layoutWeight(1)
      }
    }
    .width('100%')
    .height('100%')
  }

  @Builder
  footer() {
    Row({ space: 10 }) {
      Blank()
      Btn({ label: t('common.cancel'), onTap: () => this.onClose() })
      Btn({
        label: t('picker.here'), kind: BtnKind.PRIMARY, disabled: this.path === '/',
        onTap: () => this.onPick(this.path)
      })
    }
    .footerBar()
  }

  @Builder
  actions() {
    if (this.path !== '/') {
      IconBtn({ icon: Icons.arrowUp, label: t('files.up'), onTap: () => this.open(parentPath(this.path)) })
      IconBtn({ icon: Icons.folderPlus, label: t('files.newFolder'), onTap: () => this.mkdir() })
    }
  }

  build() {
    SheetFrame({
      title: this.title,
      subtitle: this.path,
      scroll: false,
      onClose: () => this.onClose(),
      body: (): void => this.body(),
      footer: (): void => this.footer(),
      actions: (): void => this.actions()
    })
  }
}

@Extend(Row)
function footerBar() {
  .width('100%')
  .padding({ left: 16, right: 16, top: 10, bottom: 14 })
  .border({ width: { top: 0.5 }, color: theme.c.border })
  .backgroundColor(theme.c.background)
}
