import { app, MenuItem, PageId } from '../model/AppModel';
import { LocalTransfer, transfers } from '../model/Transfers';
import { formatEta, formatSize, formatSpeed, formatTime, parentPath, percent } from '../core/Format';
import { t } from '../core/I18n';
import { Task } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { Bar, EmptyState, IconBtn, PageHeader, SegOption, Segmented } from '../components/Controls';

/**
 * 传输：本机的上传 / 下载，以及内核里的传输任务（复制、移动、删除等，§8.2）。
 * 进行中 / 已完成 / 失败分组；速度、剩余时间；取消、重试、打开所在位置。任务进度由事件流推送。
 */
@ComponentV2
export struct TransfersView {
  @Local filter: string = 'active';
  @Local refreshing: boolean = false;

  aboutToAppear(): void {
    transfers.loadTasks();
    app.backHandlers.set(PageId.TRANSFERS, () => false);
  }

  private localIn(group: string): LocalTransfer[] {
    return transfers.local.filter((x: LocalTransfer) => group === 'active' ? x.state === 'running' :
      group === 'failed' ? (x.state === 'failed' || x.state === 'canceled') : x.state === 'done');
  }

  private tasksIn(group: string): Task[] {
    return transfers.tasks.filter((x: Task) => group === 'active' ? (x.state === 'running' || x.state === 'queued') :
      group === 'failed' ? (x.state === 'failed' || x.state === 'canceled') : x.state === 'done');
  }

  private taskTitle(tk: Task): string {
    const s = tk.spec;
    if (s === undefined) {
      return tk.id;
    }
    return t('task.' + s.kind) + '  ' + (s.src ?? '') + ((s.dst ?? '').length > 0 ? '  →  ' + s.dst : '');
  }

  private taskSub(tk: Task): string {
    const parts: string[] = [];
    if ((tk.files_total ?? 0) > 0) {
      parts.push(t('task.files', tk.files_done ?? 0, tk.files_total ?? 0));
    }
    if ((tk.bytes_total ?? 0) > 0) {
      parts.push(formatSize(tk.bytes_done) + ' / ' + formatSize(tk.bytes_total));
    }
    if (tk.state === 'running' && (tk.speed ?? 0) > 0) {
      parts.push(formatSpeed(tk.speed));
      const left = ((tk.bytes_total ?? 0) - (tk.bytes_done ?? 0)) / (tk.speed ?? 1);
      const eta = formatEta(left);
      if (eta.length > 0) {
        parts.push(t('task.eta', eta));
      }
    }
    if (tk.state !== 'running') {
      parts.push(t('task.state.' + tk.state));
      parts.push(formatTime(tk.finished ?? tk.created));
    }
    return parts.join('  ·  ');
  }

  private localSub(x: LocalTransfer): string {
    const parts: string[] = [];
    parts.push(x.total >= 0 ? formatSize(x.done) + ' / ' + formatSize(x.total) : formatSize(x.done));
    if (x.state === 'running' && x.speed > 0) {
      parts.push(formatSpeed(x.speed));
      if (x.total > 0) {
        const eta = formatEta((x.total - x.done) / x.speed);
        if (eta.length > 0) {
          parts.push(t('task.eta', eta));
        }
      }
    } else if (x.state !== 'running') {
      parts.push(t('task.state.' + x.state));
    }
    return parts.join('  ·  ');
  }

  private taskMenu(tk: Task): void {
    const items: MenuItem[] = [];
    if (tk.state === 'running' || tk.state === 'queued') {
      items.push(new MenuItem(t('task.cancel'), Icons.stop, () => {
        transfers.cancelTask(tk.id).catch((e: Error) => app.fail(e));
      }, true));
    }
    if (tk.state === 'failed' || tk.state === 'canceled') {
      items.push(new MenuItem(t('task.retry'), Icons.refresh, () => {
        transfers.retryTask(tk.id).catch((e: Error) => app.fail(e));
      }));
    }
    const dst = tk.spec?.dst ?? '';
    if (dst.length > 0) {
      items.push(new MenuItem(t('task.openTarget'), Icons.folder, () => app.openFiles(parentPath(dst))));
    }
    if (tk.error !== undefined && tk.error.length > 0) {
      items.push(new MenuItem(t('task.copyError'), Icons.copy, () => app.copy(tk.error ?? '')));
    }
    app.showMenu(this.taskTitle(tk), items);
  }

  private localMenu(x: LocalTransfer): void {
    const items: MenuItem[] = [];
    if (x.state === 'running') {
      items.push(new MenuItem(t('task.cancel'), Icons.stop, () => transfers.cancel(x), true));
    }
    if (x.kind === 'upload') {
      items.push(new MenuItem(t('task.openTarget'), Icons.folder, () => app.openFiles(parentPath(x.path))));
    }
    if (x.error.length > 0) {
      items.push(new MenuItem(t('task.copyError'), Icons.copy, () => app.copy(x.error)));
    }
    app.showMenu(x.name, items);
  }

  @Builder
  localRow(x: LocalTransfer) {
    Column({ space: 6 }) {
      Row({ space: 12 }) {
        Icon({ d: x.kind === 'upload' ? Icons.upload : Icons.download, iconSize: 22,
          color: x.state === 'failed' ? theme.c.danger : theme.c.accent })
        Column({ space: 2 }) {
          Text(x.name).fontSize(Type.body).fontColor(theme.c.text).maxLines(1).textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(x.state === 'failed' ? x.error : this.localSub(x))
            .fontSize(Type.caption)
            .fontColor(x.state === 'failed' ? theme.c.danger : theme.c.text3)
            .maxLines(2)
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.localMenu(x) })
      }
      .width('100%')
      if (x.state === 'running') {
        Bar({ value: x.total > 0 ? percent(x.done, x.total) : 0 })
      }
    }
    .width('100%')
    .padding({ left: 16, right: 4, top: 10, bottom: 10 })
    .backgroundColor(theme.c.surface)
  }

  @Builder
  taskRow(tk: Task) {
    Column({ space: 6 }) {
      Row({ space: 12 }) {
        Icon({ d: Icons.transfer, iconSize: 22, color: tk.state === 'failed' ? theme.c.danger : theme.c.text2 })
        Column({ space: 2 }) {
          Text(this.taskTitle(tk)).fontSize(Type.subhead).fontColor(theme.c.text).maxLines(2)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(tk.state === 'failed' && (tk.error ?? '').length > 0 ? (tk.error ?? '') : this.taskSub(tk))
            .fontSize(Type.caption)
            .fontColor(tk.state === 'failed' ? theme.c.danger : theme.c.text3)
            .maxLines(3)
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.taskMenu(tk) })
      }
      .width('100%')
      if (tk.state === 'running') {
        Bar({ value: percent(tk.bytes_done, tk.bytes_total) })
      }
    }
    .width('100%')
    .padding({ left: 16, right: 4, top: 10, bottom: 10 })
    .backgroundColor(theme.c.surface)
  }

  @Builder
  actions() {
    IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => transfers.loadTasks() })
    if (this.filter !== 'active') {
      IconBtn({ icon: Icons.trash, label: t('task.clear'), onTap: () => transfers.clearFinished() })
    }
  }

  build() {
    Column() {
      PageHeader({
        title: t('nav.transfers'),
        showBack: !app.wide && app.fromMore,
        onBack: () => app.go(PageId.SETTINGS_HOME),
        actions: (): void => this.actions()
      })
      Row() {
        Segmented({
          options: [new SegOption('active', t('task.groupActive')), new SegOption('done', t('task.groupDone')),
            new SegOption('failed', t('task.groupFailed'))],
          selected: this.filter,
          onSelect: (v: string) => {
            this.filter = v;
          }
        })
      }
      .width('100%')
      .padding({ left: 16, right: 16, bottom: 10 })
      if (transfers.tasksError.length > 0) {
        Text(transfers.tasksError).fontSize(Type.footnote).fontColor(theme.c.danger).padding({ left: 16, right: 16, bottom: 8 })
      }
      if (this.localIn(this.filter).length === 0 && this.tasksIn(this.filter).length === 0) {
        EmptyState({ icon: Icons.transfer, title: t('task.empty.' + this.filter) })
          .layoutWeight(1)
      } else {
        Refresh({ refreshing: this.refreshing }) {
          List({ space: 0 }) {
            ForEach(this.localIn(this.filter), (x: LocalTransfer) => {
              ListItem() {
                this.localRow(x)
              }
            }, (x: LocalTransfer) => 'l' + x.id)
            ForEach(this.tasksIn(this.filter), (tk: Task) => {
              ListItem() {
                this.taskRow(tk)
              }
            }, (tk: Task) => 't' + tk.id + ':' + tk.state + ':' + (tk.bytes_done ?? 0) + ':' + (tk.files_done ?? 0))
          }
          .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 50 })
          .width('100%')
          .height('100%')
        }
        .onRefreshing(async () => {
          this.refreshing = true;
          await transfers.loadTasks();
          this.refreshing = false;
        })
        .layoutWeight(1)
      }
    }
    .width('100%')
    .height('100%')
  }
}
