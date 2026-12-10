import { abbreviation, brandColor, extraText, fileKind, kindColor, kindLabel } from '../../core/Browse';
import { Entry } from '../../core/Types';
import { theme } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { thumbs } from '../../model/Thumbs';

/** 文件夹图形（强调色，§3）：后片 + 标签 + 前片。 */
@ComponentV2
export struct FolderArt {
  @Param artWidth: number = 64;

  build() {
    Stack({ alignContent: Alignment.TopStart }) {
      Row()
        .width(this.artWidth * 0.42)
        .height(this.artWidth * 0.2)
        .borderRadius({ topLeft: this.artWidth * 0.07, topRight: this.artWidth * 0.07 })
        .backgroundColor(theme.c.folder)
        .opacity(0.55)
      Row()
        .width(this.artWidth)
        .height(this.artWidth * 0.66)
        .margin({ top: this.artWidth * 0.09 })
        .borderRadius(this.artWidth * 0.09)
        .backgroundColor(theme.c.folder)
        .opacity(0.55)
      Row()
        .width(this.artWidth)
        .height(this.artWidth * 0.58)
        .margin({ top: this.artWidth * 0.2 })
        .borderRadius(this.artWidth * 0.09)
        .backgroundColor(theme.c.folder)
    }
    .width(this.artWidth)
    .height(this.artWidth * 0.78)
  }
}

/** 文件标签图形：纸张 + 按类型着色的扩展名标签（PDF 红、文档蓝……）。 */
@ComponentV2
export struct FileTagArt {
  @Param @Require entry: Entry;
  @Param artWidth: number = 52;

  build() {
    Stack({ alignContent: Alignment.BottomStart }) {
      Column() {
        Row()
          .width('56%')
          .height(Math.max(2, this.artWidth * 0.05))
          .borderRadius(2)
          .backgroundColor(theme.c.border)
          .margin({ top: this.artWidth * 0.22 })
        Row()
          .width('40%')
          .height(Math.max(2, this.artWidth * 0.05))
          .borderRadius(2)
          .backgroundColor(theme.c.border)
          .margin({ top: this.artWidth * 0.08 })
      }
      .width(this.artWidth)
      .height(this.artWidth * 1.28)
      .alignItems(HorizontalAlign.Center)
      .borderRadius(this.artWidth * 0.12)
      .backgroundColor(theme.c.surface)
      .border({ width: 1, color: theme.c.borderStrong })
      if (kindLabel(this.entry).length > 0) {
        Text(kindLabel(this.entry))
          .fontSize(Math.max(8, Math.min(13, this.artWidth * 0.2)))
          .fontWeight(FontWeight.Bold)
          .fontColor('#FFFFFF')
          .padding({ left: 5, right: 5, top: 1, bottom: 1 })
          .borderRadius(4)
          .backgroundColor(kindColor(fileKind(this.entry), theme.dark))
          .margin({ left: -this.artWidth * 0.12, bottom: this.artWidth * 0.18 })
          .maxLines(1)
      }
    }
    .width(this.artWidth)
    .height(this.artWidth * 1.28)
  }
}

/** 存储桶图形（账号型存储的第一层）。 */
@ComponentV2
export struct BucketArt {
  @Param artWidth: number = 56;

  build() {
    Stack() {
      Icon({ d: Icons.database, iconSize: this.artWidth * 0.56, color: theme.c.accentInk, weight: 1.6 })
    }
    .width(this.artWidth)
    .height(this.artWidth)
    .borderRadius(this.artWidth * 0.24)
    .backgroundColor(theme.c.accentSoft)
  }
}

/** 存储的品牌色方块（两字以内缩写）。 */
@ComponentV2
export struct BrandSquare {
  @Param @Require name: string;
  @Param driver: string = '';
  @Param squareSize: number = 28;
  @Param remote: boolean = false;

  build() {
    Stack() {
      if (this.remote) {
        Icon({ d: Icons.server, iconSize: this.squareSize * 0.56, color: '#FFFFFF', weight: 1.8 })
      } else {
        Text(abbreviation(this.name))
          .fontSize(this.squareSize * 0.42)
          .fontWeight(FontWeight.Bold)
          .fontColor('#FFFFFF')
          .maxLines(1)
      }
    }
    .width(this.squareSize)
    .height(this.squareSize)
    .borderRadius(this.squareSize * 0.28)
    .backgroundColor(this.remote ? '#5A6B78' : brandColor(this.driver, this.name))
  }
}

/** 容量条（侧栏卡片、存储卡片）。 */
@ComponentV2
export struct CapacityBar {
  @Param used: number = 0;
  @Param total: number = 0;

  private ratio(): number {
    return this.total > 0 ? Math.max(0, Math.min(1, this.used / this.total)) : 0;
  }

  build() {
    Stack({ alignContent: Alignment.Start }) {
      Row()
        .width(`${Math.round(this.ratio() * 1000) / 10}%`)
        .height('100%')
        .borderRadius(2)
        .backgroundColor(this.ratio() > 0.9 ? theme.c.danger : (this.ratio() > 0.75 ? theme.c.warning : theme.c.accent))
    }
    .width('100%')
    .height(4)
    .borderRadius(2)
    .backgroundColor(theme.c.border)
  }
}

/**
 * 条目的缩略图区内容：先用内核的缩略图（/fs/thumb，small），没有时用驱动给的 https 缩略图地址，
 * 再没有画文件夹、存储桶或文件标签。
 */
@ComponentV2
export struct EntryArt {
  @Param @Require entry: Entry;
  @Param bucket: boolean = false;
  @Param areaWidth: number = 140;
  @Local coreThumb: string = '';

  aboutToAppear(): void {
    this.loadThumb();
  }

  @Monitor('entry')
  onEntryChange(): void {
    this.loadThumb();
  }

  private loadThumb(): void {
    const e = this.entry;
    this.coreThumb = '';
    if (this.bucket || !thumbs.wants(e)) {
      return;
    }
    const known = thumbs.peek(e, 'small');
    if (known !== undefined) {
      this.coreThumb = known;
      return;
    }
    const path = e.path;
    thumbs.get(e, 'small').then((u: string) => {
      if (this.entry.path === path) {
        this.coreThumb = u;
      }
    });
  }

  private thumb(): string {
    const a = extraText(this.entry, 'thumb');
    const b = a.length > 0 ? a : extraText(this.entry, 'thumbnail');
    return b.startsWith('https://') ? b : '';
  }

  build() {
    Stack() {
      if (this.bucket) {
        BucketArt({ artWidth: this.areaWidth * 0.36 })
      } else if (this.entry.is_dir) {
        FolderArt({ artWidth: this.areaWidth * 0.48 })
      } else if (this.coreThumb.length > 0) {
        Image(this.coreThumb)
          .width('100%')
          .height('100%')
          .objectFit(ImageFit.Cover)
          .draggable(false)
          .onError(() => {
            this.coreThumb = '';
          })
      } else if (this.thumb().length > 0) {
        Image(this.thumb())
          .width('100%')
          .height('100%')
          .objectFit(ImageFit.Cover)
          .draggable(false)
          .alt($r('app.media.app_icon'))
      } else {
        FileTagArt({ entry: this.entry, artWidth: this.areaWidth * 0.3 })
      }
    }
    .width('100%')
    .height('100%')
  }
}

/** 顶栏细进度条（已显示缓存、后台刷新时，§6）。 */
@ComponentV2
export struct TopProgress {
  @Param active: boolean = false;
  @Local pos: number = -0.4;

  private start(): void {
    this.pos = -0.4;
    this.getUIContext().animateTo({ duration: 1100, iterations: -1, curve: Curve.EaseInOut }, () => {
      this.pos = 1;
    });
  }

  build() {
    Stack({ alignContent: Alignment.Start }) {
      if (this.active) {
        Row()
          .width('40%')
          .height(2)
          .borderRadius(1)
          .backgroundColor(theme.c.accent)
          .translate({ x: `${Math.round(this.pos * 100)}%` })
      }
    }
    .width('100%')
    .height(2)
    .clip(true)
    .onAppear(() => this.start())
  }
}

/** 骨架块（加载中的占位），整体呼吸。 */
@ComponentV2
export struct SkeletonBlock {
  @Param blockWidth: Length = '100%';
  @Param blockHeight: Length = 12;
  @Param radius: number = 6;
  @Local fade: number = 1;

  private start(): void {
    this.getUIContext().animateTo({ duration: 900, iterations: -1, playMode: PlayMode.Alternate, curve: Curve.EaseInOut }, () => {
      this.fade = 0.45;
    });
  }

  build() {
    Row()
      .width(this.blockWidth)
      .height(this.blockHeight)
      .borderRadius(this.radius)
      .backgroundColor(theme.c.soft)
      .opacity(this.fade)
      .onAppear(() => this.start())
  }
}

/** 空目录插图：柔和圆底上的文件夹。 */
@ComponentV2
export struct EmptyArt {
  build() {
    Stack() {
      FolderArt({ artWidth: 56 })
    }
    .width(112)
    .height(112)
    .borderRadius(56)
    .backgroundColor(theme.c.accentSoft)
  }
}
