import { app } from '../../model/AppModel';
import { browser } from '../../model/Browser';
import { isAccountDriver } from '../../core/Browse';
import { formatSize } from '../../core/Format';
import { pick, t } from '../../core/I18n';
import { Quota, Remote, StorageInfo } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { BrandSquare, CapacityBar } from './Art';
import { localStorages, storageMenu } from './FileOps';

/** 存储卡片要显示的一项（本机存储或远程服务器）。 */
export class PlaceItem {
  name: string;
  driver: string;
  status: string;
  remote: boolean;

  constructor(name: string, driver: string, status: string, remote: boolean) {
    this.name = name;
    this.driver = driver;
    this.status = status;
    this.remote = remote;
  }
}

export function placeItems(): PlaceItem[] {
  const out: PlaceItem[] = localStorages().map((s: StorageInfo) =>
  new PlaceItem(s.name, s.driver, s.disabled === true ? 'disabled' : (s.status ?? 'ok'), false));
  app.remotes.forEach((r: Remote) => out.push(new PlaceItem(r.name, 'lemuni', r.status ?? 'ok', true)));
  return out;
}

/** 副标题：账号型是「N 个存储桶」，有容量时「已用 / 共」，否则驱动名。 */
export function placeSub(it: PlaceItem): string {
  if (it.remote) {
    return t('files.remoteServer');
  }
  if (it.status === 'auth_expired') {
    return t('status.auth_expired');
  }
  if (it.status === 'disabled') {
    return t('status.disabled');
  }
  if (isAccountDriver(it.driver)) {
    const n = browser.bucketCounts[it.name];
    return n !== undefined ? t('storage.buckets', n) : t('storage.account');
  }
  const qt: Quota | undefined = browser.quotas[it.name];
  if (qt !== undefined && (qt.total ?? 0) > 0) {
    return t('storage.usedOf', formatSize(qt.used), formatSize(qt.total));
  }
  const d = app.driver(it.driver);
  return d !== undefined ? pick(d.name, d.name_en) : it.driver;
}

export function placeQuota(it: PlaceItem): Quota | undefined {
  if (it.remote || isAccountDriver(it.driver) || it.status !== 'ok') {
    return undefined;
  }
  const qt: Quota | undefined = browser.quotas[it.name];
  return qt !== undefined && (qt.total ?? 0) > 0 ? qt : undefined;
}

function statusColor(s: string): ResourceColor {
  return s === 'auth_expired' ? theme.c.warning : theme.c.danger;
}

function showStatus(s: string): boolean {
  return s.length > 0 && s !== 'ok' && s !== 'disabled';
}

/** 侧栏的存储小卡片（§2）：品牌色方块、名称、容量条或「N 个存储桶」、状态徽标。 */
@ComponentV2
export struct SideStorageCard {
  @Param @Require item: PlaceItem;
  @Param selected: boolean = false;
  @Event onOpen: (newTab: boolean) => void = () => {};
  @Local hovered: boolean = false;

  build() {
    Row({ space: 10 }) {
      BrandSquare({ name: this.item.name, driver: this.item.driver, squareSize: theme.compact ? 26 : 30, remote: this.item.remote })
      Column({ space: 4 }) {
        Row({ space: 6 }) {
          Text(this.item.name)
            .fontSize(Type.footnote)
            .fontWeight(this.selected ? FontWeight.Bold : FontWeight.Medium)
            .fontColor(this.selected ? theme.c.accentInk : theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .flexShrink(1)
          if (showStatus(this.item.status)) {
            Text(this.item.status === 'auth_expired' ? t('status.relogin') : t('status.' + this.item.status))
              .fontSize(10)
              .fontColor(statusColor(this.item.status))
              .padding({ left: 5, right: 5, top: 1, bottom: 1 })
              .borderRadius(999)
              .backgroundColor(this.item.status === 'auth_expired' ? theme.c.warnSoft : theme.c.dangerSoft)
              .maxLines(1)
          }
        }
        if (placeQuota(this.item) !== undefined && !theme.compact) {
          CapacityBar({ used: placeQuota(this.item)?.used ?? 0, total: placeQuota(this.item)?.total ?? 0 })
        }
        Text(placeSub(this.item))
          .fontSize(11)
          .fontColor(theme.c.text3)
          .fontFeature('"tnum" on')
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
    }
    .width('100%')
    .padding({ left: 8, right: 8, top: theme.compact ? 6 : 8, bottom: theme.compact ? 6 : 8 })
    .borderRadius(12)
    .backgroundColor(this.selected ? theme.c.accentSoft : (this.hovered ? theme.c.soft : Color.Transparent))
    .border({ width: 1, color: this.selected ? theme.c.accentSoft : Color.Transparent })
    .opacity(this.item.status === 'disabled' ? 0.55 : 1)
    .onHover((h: boolean) => {
      this.hovered = h;
    })
    .onClick((ev: ClickEvent) => {
      let newTab = false;
      try {
        newTab = ev.getModifierKeyState !== undefined && ev.getModifierKeyState(['Ctrl']);
      } catch (e) {
        newTab = false;
      }
      this.onOpen(newTab);
    })
    .gesture(LongPressGesture().onAction(() => storageMenu(this.item.name, this.item.remote ? 'remote' : 'storage')))
    .onMouse((ev: MouseEvent) => {
      if (ev.button === MouseButton.Right && ev.action === MouseAction.Release) {
        storageMenu(this.item.name, this.item.remote ? 'remote' : 'storage');
      }
    })
  }
}

/** 「添加存储」虚线按钮。 */
@ComponentV2
export struct AddStorageButton {
  @Param large: boolean = false;

  build() {
    Row({ space: 8 }) {
      Icon({ d: Icons.plus, iconSize: 16, color: theme.c.text2, weight: 2 })
      Text(t('nav.addStorage')).fontSize(Type.footnote).fontColor(theme.c.text2)
    }
    .width('100%')
    .height(this.large ? 120 : 40)
    .justifyContent(FlexAlign.Center)
    .borderRadius(12)
    .border({ width: 1, color: theme.c.borderStrong, style: BorderStyle.Dashed })
    .stateStyles({ pressed: { .backgroundColor(theme.c.pressed) } })
    .onClick(() => app.requestStorage('add'))
  }
}

/** 根目录（手机「文件」首页、宽屏标签在 / 时）：全部存储的大卡片。 */
@ComponentV2
export struct StorageOverview {
  @Param paneWidth: number = 360;

  private template(): string {
    const n = Math.max(1, Math.min(4, Math.floor((this.paneWidth - 32 + 12) / (260 + 12))));
    const cols: string[] = [];
    for (let i = 0; i < n; i++) {
      cols.push('1fr');
    }
    return cols.join(' ');
  }

  build() {
    Grid() {
      ForEach(placeItems(), (it: PlaceItem) => {
        GridItem() {
          StorageTile({ item: it })
        }
      }, (it: PlaceItem) => (it.remote ? 'r:' : 's:') + it.name + ':' + it.status)
      GridItem() {
        AddStorageButton({ large: true })
      }
    }
    .columnsTemplate(this.template())
    .columnsGap(12)
    .rowsGap(12)
    .padding({ left: 16, right: 16, top: 12, bottom: 24 })
    .width('100%')
    .height('100%')
    .edgeEffect(EdgeEffect.Spring, { alwaysEnabled: true })
  }
}

/** 根目录的存储大卡片。 */
@ComponentV2
struct StorageTile {
  @Param @Require item: PlaceItem;
  @Local hovered: boolean = false;

  build() {
    Column({ space: 12 }) {
      Row({ space: 12 }) {
        BrandSquare({ name: this.item.name, driver: this.item.driver, squareSize: 40, remote: this.item.remote })
        Column({ space: 3 }) {
          Text(this.item.name)
            .fontSize(Type.callout)
            .fontWeight(FontWeight.Medium)
            .fontColor(theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(this.driverName())
            .fontSize(Type.caption)
            .fontColor(theme.c.text3)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        if (showStatus(this.item.status)) {
          Icon({ d: Icons.warning, iconSize: 18, color: statusColor(this.item.status) })
        }
      }
      .width('100%')
      Column({ space: 6 }) {
        if (placeQuota(this.item) !== undefined) {
          CapacityBar({ used: placeQuota(this.item)?.used ?? 0, total: placeQuota(this.item)?.total ?? 0 })
        }
        Text(placeSub(this.item))
          .fontSize(Type.caption)
          .fontColor(this.item.status === 'auth_expired' ? theme.c.warning : theme.c.text2)
          .fontFeature('"tnum" on')
          .maxLines(1)
      }
      .width('100%')
      .alignItems(HorizontalAlign.Start)
    }
    .width('100%')
    .height(120)
    .padding(16)
    .justifyContent(FlexAlign.SpaceBetween)
    .borderRadius(12)
    .backgroundColor(theme.c.surface)
    .border({ width: 1, color: theme.c.border })
    .shadow(this.hovered ? { radius: 24, color: theme.c.shadowStrong, offsetY: 8 } : { radius: 2, color: theme.c.shadow, offsetY: 1 })
    .opacity(this.item.status === 'disabled' ? 0.55 : 1)
    .onHover((h: boolean) => {
      this.hovered = h;
    })
    .onClick(() => browser.openStorage(this.item.name))
    .gesture(LongPressGesture().onAction(() => storageMenu(this.item.name, this.item.remote ? 'remote' : 'storage')))
    .onMouse((ev: MouseEvent) => {
      if (ev.button === MouseButton.Right && ev.action === MouseAction.Release) {
        storageMenu(this.item.name, this.item.remote ? 'remote' : 'storage');
      }
    })
  }

  private driverName(): string {
    if (this.item.remote) {
      return t('files.remoteServer');
    }
    const d = app.driver(this.item.driver);
    return d !== undefined ? pick(d.name, d.name_en) : this.item.driver;
  }
}
