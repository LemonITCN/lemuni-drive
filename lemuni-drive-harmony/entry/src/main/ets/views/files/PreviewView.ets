import { app, MenuItem } from '../../model/AppModel';
import { cacheFile, saveToDevice, shareFile, systemPreview, uriOf } from '../../model/FileActions';
import { transfers } from '../../model/Transfers';
import { thumbs } from '../../model/Thumbs';
import { errText } from '../../core/Api';
import { fileIcon, formatSize, formatTime, previewKind } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, EmptyState, IconBtn, Note } from '../../components/Controls';

/** 文本类预览最多读取的字节数。 */
const TEXT_LIMIT: number = 1024 * 1024;

/**
 * 预览：图片在应用内显示（先显示内核的大缩略图，原图下载到缓存目录后换成原图；视频、音频走在线播放 PlayerView），文本 / Markdown / 代码读前 1 MiB 以等宽字体显示，
 * PDF 与 Office 文档交给系统预览，其他类型给出保存到本机与分享。
 * 用户文件只在本机显示，不会以网页方式渲染（HTML / SVG 一律按文本显示，spec §12.2）。
 */
@ComponentV2
export struct PreviewView {
  @Param @Require entry: Entry;
  @Event onClose: () => void = () => {};
  @Local kind: string = 'none';
  @Local busy: boolean = false;
  @Local error: string = '';
  @Local localPath: string = '';
  @Local text: string = '';
  @Local truncated: boolean = false;
  /** 图片原图下载好之前先显示的大缩略图（/fs/thumb?size=large） */
  @Local thumbUri: string = '';
  private video: VideoController = new VideoController();

  aboutToAppear(): void {
    this.kind = previewKind(this.entry);
    if (this.kind === 'image' && thumbs.wants(this.entry)) {
      thumbs.get(this.entry, 'large').then((u: string) => {
        this.thumbUri = u;
      });
    }
    this.load();
  }

  private async load(): Promise<void> {
    if (this.kind === 'none') {
      return;
    }
    this.busy = true;
    this.error = '';
    try {
      if (this.kind === 'text') {
        const r = await transfers.readText(this.entry.path, TEXT_LIMIT);
        this.text = r.text;
        this.truncated = r.truncated;
      } else {
        this.localPath = await cacheFile(this.entry, 'preview');
        if (this.kind === 'system') {
          await systemPreview(this.entry, this.localPath);
        }
      }
    } catch (e) {
      this.error = errText(e as Error);
    } finally {
      this.busy = false;
    }
  }

  private more(): void {
    app.showMenu(this.entry.name, [
      new MenuItem(t('files.saveToDevice'), Icons.download, () => saveToDevice(this.entry)),
      new MenuItem(t('files.shareToApp'), Icons.share, () => shareFile(this.entry)),
      new MenuItem(t('files.copyPath'), Icons.copy, () => app.copy(this.entry.path)),
    ]);
  }

  @Builder
  body() {
    if (this.busy && this.kind === 'image' && this.thumbUri.length > 0) {
      Stack({ alignContent: Alignment.BottomEnd }) {
        Image(this.thumbUri)
          .objectFit(ImageFit.Contain)
          .width('100%')
          .height('100%')
          .draggable(false)
          .onError(() => {
            this.thumbUri = '';
          })
        LoadingProgress().width(24).height(24).color(theme.c.text3).margin(14)
      }
      .width('100%')
      .height('100%')
    } else if (this.busy) {
      Column({ space: 12 }) {
        LoadingProgress().width(32).height(32).color(theme.c.text3)
        Text(t('preview.loading')).fontSize(Type.footnote).fontColor(theme.c.text3)
      }
      .justifyContent(FlexAlign.Center)
      .width('100%')
      .height('100%')
    } else if (this.error.length > 0) {
      EmptyState({ icon: Icons.warning, title: t('preview.failed'), message: this.error, action: t('common.retry'), danger: true,
        onAction: () => this.load() })
    } else if (this.kind === 'image' && this.localPath.length > 0) {
      Image(uriOf(this.localPath))
        .objectFit(ImageFit.Contain)
        .width('100%')
        .height('100%')
        .draggable(false)
        .onError(() => {
          this.kind = 'none';
        })
    } else if ((this.kind === 'video' || this.kind === 'audio') && this.localPath.length > 0) {
      Column() {
        if (this.kind === 'audio') {
          Icon({ d: Icons.audio, iconSize: 64, color: theme.c.text3, weight: 1.2 }).margin({ bottom: 20 })
        }
        Video({ src: uriOf(this.localPath), controller: this.video })
          .width('100%')
          .height(this.kind === 'audio' ? 80 : '100%')
          .autoPlay(true)
          .controls(true)
          .objectFit(ImageFit.Contain)
      }
      .justifyContent(FlexAlign.Center)
      .width('100%')
      .height('100%')
    } else if (this.kind === 'text') {
      Column() {
        if (this.truncated) {
          Note({ text: t('preview.truncated'), tone: 'info' }).margin({ left: 12, right: 12, top: 8 })
        }
        Scroll() {
          Text(this.text)
            .fontSize(Type.footnote)
            .fontFamily(Type.mono)
            .fontColor(theme.c.text)
            .copyOption(CopyOptions.LocalDevice)
            .width('100%')
            .padding(14)
        }
        .layoutWeight(1)
        .width('100%')
        .align(Alignment.TopStart)
      }
      .width('100%')
      .height('100%')
    } else {
      Column({ space: 14 }) {
        Icon({ d: fileIcon(this.entry), iconSize: 56, color: theme.c.text3, weight: 1.2 })
        Text(this.entry.name).fontSize(Type.headline).fontColor(theme.c.text).textAlign(TextAlign.Center).maxLines(3)
        Text(formatSize(this.entry.size) + '  ·  ' + formatTime(this.entry.mod_time)).fontSize(Type.footnote).fontColor(theme.c.text3)
        Text(this.kind === 'system' ? t('preview.openedSystem') : t('preview.unsupported'))
          .fontSize(Type.footnote).fontColor(theme.c.text2).textAlign(TextAlign.Center)
        Row({ space: 10 }) {
          if (this.kind === 'system' && this.localPath.length > 0) {
            Btn({ label: t('preview.openAgain'), icon: Icons.externalLink, onTap: () => {
              systemPreview(this.entry, this.localPath).catch((e: Error) => app.fail(e));
            } })
          }
          Btn({ label: t('files.saveToDevice'), icon: Icons.download, kind: BtnKind.PRIMARY, onTap: () => saveToDevice(this.entry) })
          Btn({ label: t('files.shareToApp'), icon: Icons.share, onTap: () => shareFile(this.entry) })
        }
      }
      .padding(24)
      .justifyContent(FlexAlign.Center)
      .width('100%')
      .height('100%')
    }
  }

  build() {
    Column() {
      Row({ space: 4 }) {
        IconBtn({ icon: Icons.chevronLeft, label: t('common.close'), onTap: () => this.onClose() })
        Column({ space: 1 }) {
          Text(this.entry.name)
            .fontSize(Type.headline)
            .fontWeight(FontWeight.Bold)
            .fontColor(theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(formatSize(this.entry.size))
            .fontSize(Type.caption)
            .fontColor(theme.c.text3)
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        IconBtn({ icon: Icons.share, label: t('files.shareToApp'), onTap: () => shareFile(this.entry) })
        IconBtn({ icon: '', fillIcon: Icons.moreVFill, label: t('common.more'), onTap: () => this.more() })
      }
      .width('100%')
      .height(56)
      .padding({ left: 8, right: 8 })
      Divider().strokeWidth(0.5).color(theme.c.border)
      Column() {
        this.body()
      }
      .layoutWeight(1)
      .width('100%')
      .backgroundColor(this.kind === 'image' || this.kind === 'video' ? (theme.c.dark ? '#000000' : '#F0F0EE') : theme.c.background)
    }
    .width('100%')
    .height('100%')
    .backgroundColor(theme.c.background)
    .transition(TransitionEffect.OPACITY.animation({ duration: 160 }))
  }
}
