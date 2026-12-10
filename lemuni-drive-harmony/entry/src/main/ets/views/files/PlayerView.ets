import { media } from '@kit.MediaKit';
import { PiPWindow, window } from '@kit.ArkUI';
import { http } from '@kit.NetworkKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { app, MenuItem } from '../../model/AppModel';
import { saveToDevice } from '../../model/FileActions';
import { api, errorFrom, errText } from '../../core/Api';
import { formatSize, previewKind } from '../../core/Format';
import { t } from '../../core/I18n';
import { defaultQuality, formatClock, ORIGINAL_ID, PlayInfo, qualities, Quality, SPEEDS, speedLabel } from '../../core/Play';
import { Entry, Remote } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind } from '../../components/Controls';
import { filesUi } from './FileOps';

const TAG = 'LemuniDrive';

/** 播放器自己的几个图标（24x24 描边，与 theme/Icons 同一画法；那份由 Web 图标生成，不手改）。 */
class PlayerIcons {
  static readonly pause: string = 'M8 5.5v13M16 5.5v13';
  static readonly volume: string = 'M4.5 9.5h3l4.5-4v13l-4.5-4h-3z M15.5 9a4 4 0 0 1 0 6 M18 6.5a7.5 7.5 0 0 1 0 11';
  static readonly mute: string = 'M4.5 9.5h3l4.5-4v13l-4.5-4h-3z M16 9.5l5 5M21 9.5l-5 5';
  static readonly pip: string = 'M4.5 5.5h15a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1h-15a1 1 0 0 1-1-1v-11a1 1 0 0 1 1-1z M12.5 12h5.5v4h-5.5z';
}

/** 控制条自动隐藏前的等待时间。 */
const HIDE_AFTER_MS: number = 3000;

function speedEnum(v: number): media.PlaybackSpeed {
  if (v <= 0.5) {
    return media.PlaybackSpeed.SPEED_FORWARD_0_50_X;
  }
  if (v <= 0.75) {
    return media.PlaybackSpeed.SPEED_FORWARD_0_75_X;
  }
  if (v <= 1) {
    return media.PlaybackSpeed.SPEED_FORWARD_1_00_X;
  }
  if (v <= 1.25) {
    return media.PlaybackSpeed.SPEED_FORWARD_1_25_X;
  }
  if (v <= 1.5) {
    return media.PlaybackSpeed.SPEED_FORWARD_1_50_X;
  }
  if (v <= 1.75) {
    return media.PlaybackSpeed.SPEED_FORWARD_1_75_X;
  }
  return media.PlaybackSpeed.SPEED_FORWARD_2_00_X;
}

/** 管理远程服务器时播放地址要拼的服务器对外地址（spec §15.6：path 拼在服务器地址后）。 */
function remoteBase(): string {
  if (api.target <= 0) {
    return '';
  }
  if (app.managing !== null && app.managing.id === api.target) {
    return app.managing.url;
  }
  const r = app.remotes.find((x: Remote) => x.id === api.target);
  return r !== undefined ? r.url : '';
}

/**
 * 在线播放窗口（docs/spec.md §15.6）：POST /fs/play 取地址，AVPlayer + XComponent 边下边播，不先下载整份文件。
 * - 默认选流：原文件格式本端能直接播时用「原画」，否则用网盘转码流的默认档；都没有时提示不能在线播放并给「下载」。
 * - 播放 / 暂停、进度拖动、音量、倍速 0.5～2、清晰度（「原画」+ 网盘各档，切换时保持播放位置）、全屏、画中画（系统支持时）。
 * - 播放出错时向播放地址再取一次，把内核返回的错误信息（需要会员、取分片失败等）显示出来，并可改用「原画」。
 * 视频黑底，音频跟随主题。
 */
@ComponentV2
export struct PlayerView {
  @Param @Require entry: Entry;
  @Event onClose: () => void = () => {};

  /** loading（取地址）/ ready / unsupported / failed（取地址失败或播放出错）/ transcoding */
  @Local phase: string = 'loading';
  @Local message: string = '';
  @Local list: Quality[] = [];
  @Local current: string = '';
  @Local playing: boolean = false;
  @Local preparing: boolean = false;
  @Local buffering: boolean = false;
  @Local duration: number = 0;
  @Local posMs: number = 0;
  @Local dragging: boolean = false;
  @Local speed: number = 1;
  @Local volume: number = 1;
  @Local videoW: number = 0;
  @Local videoH: number = 0;
  @Local areaW: number = 0;
  @Local areaH: number = 0;
  @Local fullscreen: boolean = false;
  @Local controls: boolean = true;
  @Local volumeOpen: boolean = false;
  @Local inPiP: boolean = false;

  private audio: boolean = false;
  private info: PlayInfo | null = null;
  private player: media.AVPlayer | null = null;
  private xc: XComponentController = new XComponentController();
  private surfaceId: string = '';
  private waitingSurface: boolean = false;
  private resumeAt: number = 0;
  private hideTimer: number = -1;
  private pip: PiPWindow.PiPController | null = null;
  private pipRestoring: boolean = false;
  private closed: boolean = false;

  aboutToAppear(): void {
    this.audio = previewKind(this.entry) === 'audio';
    this.closed = false;
    filesUi.playerBack = (): boolean => this.back();
    this.load();
  }

  aboutToDisappear(): void {
    this.closed = true;
    filesUi.playerBack = null;
    this.clearHide();
    this.setFullscreen(false);
    this.keepScreenOn(false);
    const pip = this.pip;
    this.pip = null;
    if (pip !== null) {
      try {
        pip.off('stateChange');
        pip.off('controlPanelActionEvent');
      } catch (e) {
        // 忽略
      }
      pip.stopPiP().catch(() => {});
    }
    const p = this.player;
    this.player = null;
    if (p !== null) {
      p.release().catch(() => {});
    }
  }

  /** 返回键：全屏时先退出全屏。 */
  back(): boolean {
    if (this.fullscreen) {
      this.setFullscreen(false);
      return true;
    }
    if (this.volumeOpen) {
      this.volumeOpen = false;
      return true;
    }
    return false;
  }

  // ---- 取播放地址 ----

  private async load(): Promise<void> {
    this.phase = 'loading';
    this.message = '';
    try {
      const body: Record<string, string> = { 'path': this.entry.path };
      const info = await api.post<PlayInfo>('/fs/play', body);
      if (this.closed) {
        return;
      }
      this.info = info;
      this.list = qualities(info, remoteBase(), t('player.original'));
      const id = defaultQuality(info, this.list);
      if (id.length > 0) {
        this.phase = 'ready';
        this.select(id, 0);
        return;
      }
      if (this.list.length === 0 && (info.original ?? null) !== null) {
        this.fail(t('player.noAddress'));
      } else if (info.transcoding === true) {
        this.phase = 'transcoding';
        this.message = t('player.transcoding');
      } else {
        this.phase = 'unsupported';
      }
    } catch (e) {
      if (!this.closed) {
        this.fail(errText(e as Error));
      }
    }
  }

  private fail(msg: string): void {
    this.phase = 'failed';
    this.message = msg;
    this.playing = false;
    this.preparing = false;
    this.buffering = false;
    this.controls = true;
    this.clearHide();
    this.keepScreenOn(false);
  }

  private quality(id: string): Quality | undefined {
    return this.list.find((q: Quality) => q.id === id);
  }

  private hasOriginal(): boolean {
    return this.quality(ORIGINAL_ID) !== undefined;
  }

  /** 切到某一档（at：从哪个位置继续，毫秒）。 */
  private select(id: string, at: number): void {
    const q = this.quality(id);
    if (q === undefined) {
      return;
    }
    this.current = id;
    this.phase = 'ready';
    this.message = '';
    this.open(q.url, at).catch((e: Error) => this.fail(errText(e)));
  }

  // ---- AVPlayer ----

  private async open(url: string, at: number): Promise<void> {
    this.resumeAt = at;
    this.preparing = true;
    this.buffering = false;
    this.playing = false;
    if (this.player === null) {
      const p = await media.createAVPlayer();
      if (this.closed) {
        p.release().catch(() => {});
        return;
      }
      this.bind(p);
      this.player = p;
    } else {
      await this.player.reset();
    }
    if (this.player !== null && !this.closed) {
      this.player.url = url;
    }
  }

  private bind(p: media.AVPlayer): void {
    p.on('stateChange', (state: string) => {
      if (this.closed) {
        return;
      }
      switch (state) {
        case 'initialized':
          if (this.audio) {
            p.prepare().catch((e: BusinessError) => this.onError(e));
          } else if (this.surfaceId.length > 0) {
            p.surfaceId = this.surfaceId;
            p.prepare().catch((e: BusinessError) => this.onError(e));
          } else {
            this.waitingSurface = true;
          }
          break;
        case 'prepared':
          this.onPrepared(p);
          break;
        case 'playing':
          this.playing = true;
          this.preparing = false;
          this.keepScreenOn(!this.audio);
          this.updatePiPStatus();
          this.scheduleHide();
          break;
        case 'paused':
        case 'completed':
        case 'stopped':
          this.playing = false;
          this.keepScreenOn(false);
          this.updatePiPStatus();
          this.controls = true;
          this.clearHide();
          break;
        default:
          break;
      }
    });
    p.on('error', (e: BusinessError) => this.onError(e));
    p.on('timeUpdate', (ms: number) => {
      if (!this.dragging) {
        this.posMs = ms;
      }
    });
    p.on('durationUpdate', (ms: number) => {
      if (ms > 0) {
        this.duration = ms;
      }
    });
    p.on('videoSizeChange', (w: number, h: number) => {
      this.videoW = w;
      this.videoH = h;
      if (this.pip !== null && w > 0 && h > 0) {
        try {
          this.pip.updateContentSize(w, h);
        } catch (e) {
          // 忽略
        }
      }
    });
    p.on('bufferingUpdate', (type: media.BufferingInfoType, value: number) => {
      if (type === media.BufferingInfoType.BUFFERING_START) {
        this.buffering = true;
      } else if (type === media.BufferingInfoType.BUFFERING_END) {
        this.buffering = false;
      }
    });
  }

  private onPrepared(p: media.AVPlayer): void {
    this.duration = p.duration > 0 ? p.duration : 0;
    try {
      p.setSpeed(speedEnum(this.speed));
      p.setVolume(this.volume);
    } catch (e) {
      hilog.warn(0x4c44, TAG, 'player speed / volume failed');
    }
    if (this.resumeAt > 0 && this.duration > 0) {
      try {
        p.seek(Math.min(this.resumeAt, this.duration - 1000), media.SeekMode.SEEK_CLOSEST);
      } catch (e) {
        // 状态不对时忽略
      }
      this.posMs = this.resumeAt;
    }
    this.resumeAt = 0;
    p.play().catch((e: BusinessError) => this.onError(e));
  }

  private onError(e: BusinessError): void {
    if (this.closed) {
      return;
    }
    hilog.warn(0x4c44, TAG, 'player error %{public}d', e.code);
    const q = this.quality(this.current);
    const fallback = t('player.failedCode', e.code ?? 0);
    this.fail(fallback);
    if (q !== undefined) {
      // 播放器只给错误码：向同一地址再取一次，拿内核 / 网盘的错误说明（需要会员、取分片失败等）
      this.probe(q.url).then((msg: string) => {
        if (msg.length > 0 && !this.closed && this.phase === 'failed' && this.current === q.id) {
          this.message = msg;
        }
      });
    }
  }

  private async probe(url: string): Promise<string> {
    const h = http.createHttp();
    try {
      const hdr: Record<string, string> = { 'Range': 'bytes=0-0' };
      const r = await h.request(url, {
        method: http.RequestMethod.GET,
        header: hdr,
        expectDataType: http.HttpDataType.STRING,
        connectTimeout: 8000,
        readTimeout: 15000
      });
      if (r.responseCode >= 400) {
        return errText(errorFrom(r.responseCode, String(r.result)));
      }
    } catch (e) {
      return '';
    } finally {
      h.destroy();
    }
    return '';
  }

  private onSurface(): void {
    try {
      this.surfaceId = this.xc.getXComponentSurfaceId();
    } catch (e) {
      this.surfaceId = '';
    }
    const p = this.player;
    if (this.waitingSurface && p !== null && this.surfaceId.length > 0) {
      this.waitingSurface = false;
      p.surfaceId = this.surfaceId;
      p.prepare().catch((e: BusinessError) => this.onError(e));
    }
  }

  // ---- 操作 ----

  private toggle(): void {
    const p = this.player;
    if (p === null) {
      return;
    }
    if (this.playing) {
      p.pause().catch(() => {});
    } else if (p.state === 'completed') {
      try {
        p.seek(0, media.SeekMode.SEEK_PREV_SYNC);
      } catch (e) {
        // 状态不对时忽略
      }
      p.play().catch((e: BusinessError) => this.onError(e));
    } else if (p.state === 'prepared' || p.state === 'paused') {
      p.play().catch((e: BusinessError) => this.onError(e));
    }
    this.poke();
  }

  private seekTo(ms: number): void {
    const p = this.player;
    this.posMs = ms;
    if (p === null || this.duration <= 0) {
      return;
    }
    if (p.state === 'prepared' || p.state === 'playing' || p.state === 'paused' || p.state === 'completed') {
      try {
        p.seek(Math.max(0, Math.min(ms, this.duration)), media.SeekMode.SEEK_CLOSEST);
      } catch (e) {
        // 状态不对时忽略
      }
    }
  }

  private setVolume(v: number): void {
    this.volume = Math.max(0, Math.min(1, v));
    try {
      this.player?.setVolume(this.volume);
    } catch (e) {
      // 未就绪时等 prepared 再设
    }
  }

  private speedMenu(): void {
    this.poke();
    app.showMenu(t('player.speed'), SPEEDS.map((v: number) => new MenuItem(speedLabel(v), this.speed === v ? Icons.check : '', () => {
      this.speed = v;
      try {
        this.player?.setSpeed(speedEnum(v));
      } catch (e) {
        // 未就绪时等 prepared 再设
      }
    })));
  }

  private qualityMenu(): void {
    this.poke();
    app.showMenu(t('player.quality'), this.list.map((q: Quality) => new MenuItem(q.label, this.current === q.id ? Icons.check : '',
      () => {
        if (q.id !== this.current || this.phase !== 'ready') {
          this.select(q.id, this.posMs);
        }
      })));
  }

  private currentLabel(): string {
    const q = this.quality(this.current);
    return q !== undefined ? q.label : t('player.quality');
  }

  // ---- 全屏、常亮、画中画 ----

  private setFullscreen(on: boolean): void {
    if (this.fullscreen === on) {
      return;
    }
    this.fullscreen = on;
    const win: window.Window | null = app.window;
    if (win === null) {
      return;
    }
    try {
      win.setWindowLayoutFullScreen(on).catch(() => {});
      win.setSpecificSystemBarEnabled('status', !on).catch(() => {});
      win.setSpecificSystemBarEnabled('navigationIndicator', !on).catch(() => {});
      // 手机竖屏看横向视频：全屏时转横屏；退出时恢复应用的方向设置（module.json5：auto_rotation_restricted）
      const landscapeVideo = this.videoW > this.videoH && this.videoH > 0;
      if (on && landscapeVideo && !app.wide && app.windowHeight > app.windowWidth) {
        win.setPreferredOrientation(window.Orientation.AUTO_ROTATION_LANDSCAPE_RESTRICTED).catch(() => {});
      } else if (!on) {
        win.setPreferredOrientation(window.Orientation.AUTO_ROTATION_RESTRICTED).catch(() => {});
      }
    } catch (e) {
      hilog.warn(0x4c44, TAG, 'fullscreen failed');
    }
    this.poke();
  }

  private keepScreenOn(on: boolean): void {
    const win: window.Window | null = app.window;
    if (win === null) {
      return;
    }
    try {
      win.setWindowKeepScreenOn(on).catch(() => {});
    } catch (e) {
      // 忽略
    }
  }

  private pipSupported(): boolean {
    if (this.audio) {
      return false;
    }
    try {
      return PiPWindow.isPiPEnabled();
    } catch (e) {
      return false;
    }
  }

  private async startPiP(): Promise<void> {
    if (app.context === null || this.player === null) {
      return;
    }
    try {
      if (this.pip === null) {
        const cfg: PiPWindow.PiPConfiguration = {
          context: app.context,
          componentController: this.xc,
          templateType: PiPWindow.PiPTemplateType.VIDEO_PLAY,
          contentWidth: this.videoW > 0 ? this.videoW : 1920,
          contentHeight: this.videoH > 0 ? this.videoH : 1080
        };
        const c = await PiPWindow.create(cfg);
        c.on('stateChange', (state: PiPWindow.PiPState, reason: string) => this.onPiPState(state));
        c.on('controlPanelActionEvent', (event: PiPWindow.PiPActionEventType, status?: number) => {
          if (event === 'playbackStateChanged') {
            const p = this.player;
            if (p === null) {
              return;
            }
            if (status === 1) {
              p.play().catch(() => {});
            } else {
              p.pause().catch(() => {});
            }
          }
        });
        this.pip = c;
      }
      await this.pip.startPiP();
    } catch (e) {
      hilog.warn(0x4c44, TAG, 'pip failed %{public}s', (e as BusinessError).message ?? '');
      app.showToast(t('player.pipFailed'), true);
    }
  }

  private onPiPState(state: PiPWindow.PiPState): void {
    if (state === PiPWindow.PiPState.STARTED) {
      this.inPiP = true;
      this.pipRestoring = false;
      this.updatePiPStatus();
    } else if (state === PiPWindow.PiPState.ABOUT_TO_RESTORE) {
      this.pipRestoring = true;
    } else if (state === PiPWindow.PiPState.STOPPED) {
      // 点画中画的关闭：暂停；点画中画回到应用：继续
      if (!this.pipRestoring && this.playing) {
        this.player?.pause().catch(() => {});
      }
      this.inPiP = false;
      this.pipRestoring = false;
    } else if (state === PiPWindow.PiPState.ERROR) {
      this.inPiP = false;
      app.showToast(t('player.pipFailed'), true);
    }
  }

  private updatePiPStatus(): void {
    if (this.pip === null || !this.inPiP) {
      return;
    }
    try {
      this.pip.updatePiPControlStatus(PiPWindow.PiPControlType.VIDEO_PLAY_PAUSE,
        this.playing ? PiPWindow.PiPControlStatus.PLAY : PiPWindow.PiPControlStatus.PAUSE);
    } catch (e) {
      // 旧系统没有这个接口
    }
  }

  // ---- 控制条显示 ----

  private clearHide(): void {
    if (this.hideTimer >= 0) {
      clearTimeout(this.hideTimer);
      this.hideTimer = -1;
    }
  }

  private scheduleHide(): void {
    this.clearHide();
    if (this.audio || !this.playing) {
      return;
    }
    this.hideTimer = setTimeout(() => {
      this.hideTimer = -1;
      if (this.playing && !this.dragging && !this.volumeOpen) {
        this.controls = false;
      }
    }, HIDE_AFTER_MS);
  }

  /** 有操作：显示控制条并重新计时。 */
  private poke(): void {
    this.controls = true;
    this.scheduleHide();
  }

  // ---- 界面 ----

  private fg(): ResourceColor {
    return this.audio ? theme.c.text : '#FFFFFF';
  }

  private fg2(): ResourceColor {
    return this.audio ? theme.c.text3 : 'rgba(255,255,255,0.72)';
  }

  private surfaceWidth(): number {
    if (this.videoW <= 0 || this.videoH <= 0 || this.areaW <= 0 || this.areaH <= 0) {
      return this.areaW;
    }
    const s = Math.min(this.areaW / this.videoW, this.areaH / this.videoH);
    return this.videoW * s;
  }

  private surfaceHeight(): number {
    if (this.videoW <= 0 || this.videoH <= 0 || this.areaW <= 0 || this.areaH <= 0) {
      return this.areaH;
    }
    const s = Math.min(this.areaW / this.videoW, this.areaH / this.videoH);
    return this.videoH * s;
  }

  @Builder
  ctlBtn(icon: string, fill: string, label: string, run: () => void) {
    Stack() {
      Icon({ d: icon, fillD: fill, iconSize: 22, color: this.fg(), weight: 1.8 })
    }
    .width(40)
    .height(40)
    .borderRadius(20)
    .accessibilityText(label)
    .stateStyles({
      pressed: { .backgroundColor(this.audio ? theme.c.pressed : 'rgba(255,255,255,0.16)') }
    })
    .onClick(() => run())
  }

  @Builder
  textBtn(text: string, label: string, run: () => void) {
    Text(text)
      .fontSize(Type.footnote)
      .fontWeight(FontWeight.Medium)
      .fontColor(this.fg())
      .maxLines(1)
      .padding({ left: 10, right: 10 })
      .height(32)
      .borderRadius(16)
      .border({ width: 1, color: this.audio ? theme.c.border : 'rgba(255,255,255,0.35)' })
      .accessibilityText(label)
      .onClick(() => run())
  }

  @Builder
  volumePanel() {
    Row({ space: 8 }) {
      Stack() {
        Icon({ d: this.volume > 0 ? PlayerIcons.volume : PlayerIcons.mute, iconSize: 20, color: theme.c.text2, weight: 1.8 })
      }
      .width(32)
      .height(32)
      .accessibilityText(this.volume > 0 ? t('player.mute') : t('player.unmute'))
      .onClick(() => this.setVolume(this.volume > 0 ? 0 : 1))
      Slider({ value: Math.round(this.volume * 100), min: 0, max: 100, step: 1 })
        .width(160)
        .selectedColor(theme.c.accent)
        .onChange((v: number) => this.setVolume(v / 100))
    }
    .padding({ left: 8, right: 12, top: 6, bottom: 6 })
  }

  @Builder
  topBar() {
    Row({ space: 4 }) {
      this.ctlBtn(Icons.chevronLeft, '', t('common.close'), () => this.onClose())
      Column({ space: 1 }) {
        Text(this.entry.name)
          .fontSize(Type.headline)
          .fontWeight(FontWeight.Bold)
          .fontColor(this.fg())
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        if (!this.fullscreen) {
          Text(formatSize(this.entry.size))
            .fontSize(Type.caption)
            .fontColor(this.fg2())
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      if (this.list.length > 0) {
        this.textBtn(this.currentLabel(), t('player.quality'), () => this.qualityMenu())
      }
    }
    .width('100%')
    .height(56)
    .padding({ left: 8, right: 12 })
    .linearGradient({ angle: 180, colors: [[this.audio ? 'rgba(0,0,0,0)' : 'rgba(0,0,0,0.55)', 0], ['rgba(0,0,0,0)', 1]] })
  }

  @Builder
  bottomBar() {
    Column({ space: 2 }) {
      Row({ space: 8 }) {
        Text(formatClock(this.posMs)).fontSize(Type.caption).fontColor(this.fg2()).fontFeature('"tnum" on')
        Slider({ value: Math.min(this.posMs, Math.max(this.duration, 1)), min: 0, max: Math.max(this.duration, 1), step: 1 })
          .layoutWeight(1)
          .enabled(this.duration > 0)
          .selectedColor(theme.c.accent)
          .trackColor(this.audio ? theme.c.border : 'rgba(255,255,255,0.3)')
          .blockColor('#FFFFFF')
          .onChange((v: number, mode: SliderChangeMode) => {
            if (mode === SliderChangeMode.Begin) {
              this.dragging = true;
              this.clearHide();
            }
            this.posMs = v;
            if (mode === SliderChangeMode.End || mode === SliderChangeMode.Click) {
              this.dragging = false;
              this.seekTo(v);
              this.poke();
            }
          })
        Text(formatClock(this.duration)).fontSize(Type.caption).fontColor(this.fg2()).fontFeature('"tnum" on')
      }
      .width('100%')
      Row({ space: 4 }) {
        this.ctlBtn(this.playing ? PlayerIcons.pause : '', this.playing ? '' : Icons.play,
          this.playing ? t('player.pause') : t('player.play'), () => this.toggle())
        Stack() {
          Icon({ d: this.volume > 0 ? PlayerIcons.volume : PlayerIcons.mute, iconSize: 22, color: this.fg(), weight: 1.8 })
        }
        .width(40)
        .height(40)
        .borderRadius(20)
        .accessibilityText(t('player.volume'))
        .bindPopup(this.volumeOpen, {
          builder: () => this.volumePanel(),
          placement: Placement.Top,
          onStateChange: (e) => {
            if (!e.isVisible) {
              this.volumeOpen = false;
              this.scheduleHide();
            }
          }
        })
        .onClick(() => {
          this.volumeOpen = !this.volumeOpen;
          this.clearHide();
        })
        Blank()
        this.textBtn(speedLabel(this.speed), t('player.speed'), () => this.speedMenu())
        if (this.pipSupported()) {
          this.ctlBtn(PlayerIcons.pip, '', t('player.pip'), () => {
            this.startPiP();
          })
        }
        if (!this.audio) {
          this.ctlBtn(this.fullscreen ? Icons.collapse : Icons.expand, '',
            this.fullscreen ? t('player.exitFullscreen') : t('player.fullscreen'), () => this.setFullscreen(!this.fullscreen))
        }
      }
      .width('100%')
    }
    .width('100%')
    .padding({ left: 12, right: 12, top: 18, bottom: 10 })
    .linearGradient({ angle: 180, colors: [['rgba(0,0,0,0)', 0], [this.audio ? 'rgba(0,0,0,0)' : 'rgba(0,0,0,0.6)', 1]] })
  }

  @Builder
  messagePanel() {
    Column({ space: 12 }) {
      Icon({ d: this.phase === 'unsupported' ? (this.audio ? Icons.audio : Icons.video) : Icons.warning, iconSize: 44,
        color: this.fg2(), weight: 1.4 })
      Text(this.phase === 'unsupported' ? t('player.unsupported') :
        (this.phase === 'transcoding' ? t('player.transcodingTitle') : t('player.failed')))
        .fontSize(Type.headline)
        .fontWeight(FontWeight.Bold)
        .fontColor(this.fg())
        .textAlign(TextAlign.Center)
      if (this.message.length > 0) {
        Text(this.message)
          .fontSize(Type.footnote)
          .fontColor(this.fg2())
          .textAlign(TextAlign.Center)
          .maxLines(6)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
      }
      Row({ space: 10 }) {
        if (this.phase === 'unsupported') {
          Btn({ label: t('player.download'), icon: Icons.download, kind: BtnKind.PRIMARY, onTap: () => saveToDevice(this.entry) })
        } else {
          if (this.current !== ORIGINAL_ID && this.hasOriginal()) {
            Btn({ label: t('player.useOriginal'), kind: BtnKind.PRIMARY, onTap: () => this.select(ORIGINAL_ID, this.posMs) })
          }
          Btn({ label: t('common.retry'), icon: Icons.refresh, onTap: () => {
            if (this.current.length > 0 && this.phase === 'failed' && this.quality(this.current) !== undefined) {
              this.select(this.current, this.posMs);
            } else {
              this.load();
            }
          } })
        }
      }
      .margin({ top: 4 })
    }
    .padding(28)
    .constraintSize({ maxWidth: 440 })
    .alignItems(HorizontalAlign.Center)
  }

  @Builder
  stage() {
    Stack() {
      if (!this.audio && (this.phase === 'ready' || this.phase === 'failed')) {
        XComponent({ id: 'lmd_player_surface', type: XComponentType.SURFACE, controller: this.xc })
          .onLoad(() => this.onSurface())
          .width(this.surfaceWidth())
          .height(this.surfaceHeight())
          .visibility(this.phase === 'ready' ? Visibility.Visible : Visibility.Hidden)
      }
      if (this.audio && this.phase === 'ready') {
        Column({ space: 16 }) {
          Stack() {
            Icon({ d: Icons.audio, iconSize: 56, color: theme.c.accentInk, weight: 1.4 })
          }
          .width(120)
          .height(120)
          .borderRadius(28)
          .backgroundColor(theme.c.accentSoft)
          Text(this.entry.name)
            .fontSize(Type.headline)
            .fontColor(theme.c.text)
            .maxLines(2)
            .textAlign(TextAlign.Center)
            .padding({ left: 24, right: 24 })
        }
      }
      if (this.phase === 'loading' || (this.phase === 'ready' && (this.preparing || this.buffering))) {
        LoadingProgress().width(40).height(40).color(this.fg2())
      }
      if (this.phase === 'unsupported' || this.phase === 'failed' || this.phase === 'transcoding') {
        this.messagePanel()
      }
    }
    .width('100%')
    .height('100%')
    .onAreaChange((o: Area, n: Area) => {
      this.areaW = Number(n.width);
      this.areaH = Number(n.height);
    })
    .onClick(() => {
      if (this.phase !== 'ready' || this.audio) {
        return;
      }
      if (this.controls && this.playing) {
        this.controls = false;
        this.clearHide();
      } else {
        this.poke();
      }
    })
  }

  build() {
    Stack({ alignContent: Alignment.Top }) {
      if (this.audio) {
        // 音频：标题栏、居中封面、底部控制条依次排开
        Column() {
          this.topBar()
          Divider().strokeWidth(0.5).color(theme.c.border)
          Column() {
            this.stage()
          }
          .layoutWeight(1)
          .width('100%')
          if (this.phase === 'ready') {
            this.bottomBar()
          }
        }
        .width('100%')
        .height('100%')
      } else {
        // 视频：画面铺满，标题栏与控制条浮在上下，播放时自动隐藏
        this.stage()
        if (this.controls || this.phase !== 'ready') {
          this.topBar()
        }
        if (this.controls && this.phase === 'ready') {
          Column() {
            this.bottomBar()
          }
          .width('100%')
          .height('100%')
          .justifyContent(FlexAlign.End)
          .hitTestBehavior(HitTestMode.Transparent)
        }
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor(this.audio ? theme.c.background : '#000000')
    .transition(TransitionEffect.OPACITY.animation({ duration: 160 }))
  }
}
