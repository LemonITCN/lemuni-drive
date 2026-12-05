import { app, DialogReq, MenuItem } from '../model/AppModel';
import { t } from '../core/I18n';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from './Icon';
import { Btn, BtnKind, InfoTip } from './Controls';
import { DeleteAction, DeletePlan, emulatedTip, purgeNote, trashNote } from '../core/DeleteChoice';

/** 提示条：顶部居中，点一下收起。 */
@ComponentV2
export struct ToastHost {
  build() {
    Column() {
      if (app.toast !== null) {
        Row({ space: 8 }) {
          Icon({
            d: app.toast.error ? Icons.warning : Icons.success,
            iconSize: 18,
            weight: 2,
            color: app.toast.error ? theme.c.danger : theme.c.success
          })
          Text(app.toast.text)
            .fontSize(Type.subhead)
            .fontColor(theme.c.text)
            .maxLines(4)
            .flexShrink(1)
        }
        .padding({ left: 14, right: 16, top: 10, bottom: 10 })
        .borderRadius(12)
        .backgroundColor(theme.c.surface)
        .border({ width: 0.5, color: theme.c.borderStrong })
        .shadow({ radius: 16, color: theme.c.shadow, offsetY: 4 })
        .constraintSize({ maxWidth: '90%' })
        .transition(TransitionEffect.translate({ y: -40 }).combine(TransitionEffect.OPACITY).animation({ duration: 220 }))
        .onClick(() => {
          app.toast = null;
        })
      }
    }
    .width('100%')
    .padding({ top: 12 })
    .alignItems(HorizontalAlign.Center)
    .hitTestBehavior(HitTestMode.Transparent)
  }
}

/** 确认 / 输入对话框。 */
@ComponentV2
export struct DialogHost {
  private finish(d: DialogReq, ok: boolean): void {
    app.dialog = null;
    d.resolve(ok ? d.value : null);
  }

  build() {
    if (app.dialog !== null) {
      Stack() {
        Column()
          .width('100%')
          .height('100%')
          .backgroundColor(theme.c.scrim)
          .onClick(() => {
            if (app.dialog !== null) {
              this.finish(app.dialog, false);
            }
          })
        DialogCard({ d: app.dialog, onDone: (ok: boolean) => {
          if (app.dialog !== null) {
            this.finish(app.dialog, ok);
          }
        } })
      }
      .width('100%')
      .height('100%')
      .transition(TransitionEffect.OPACITY.animation({ duration: 150 }))
    }
  }
}

@ComponentV2
struct DialogCard {
  @Param @Require d: DialogReq;
  @Event onDone: (ok: boolean) => void = () => {};

  build() {
    Column({ space: 14 }) {
      Text(this.d.title).fontSize(Type.headline).fontWeight(FontWeight.Bold).fontColor(theme.c.text).width('100%')
      if (this.d.message.length > 0) {
        Text(this.d.message).fontSize(Type.subhead).fontColor(theme.c.text2).width('100%')
      }
      if (this.d.input) {
        TextInput({ text: this.d.value, placeholder: this.d.placeholder })
          .fontSize(Type.callout)
          .fontColor(theme.c.text)
          .backgroundColor(theme.c.soft)
          .borderRadius(10)
          .height(42)
          .defaultFocus(true)
          .onChange((v: string) => {
            this.d.value = v;
          })
          .onSubmit(() => this.onDone(true))
      }
      if (this.d.del !== null) {
        DeleteChoices({ plan: this.d.del, onPick: (v: string | null) => {
          this.d.value = v ?? '';
          this.onDone(v !== null);
        } })
      } else if (this.d.choiceKeys.length > 0) {
        if (this.d.checkLabel.length > 0) {
          Row({ space: 8 }) {
            Checkbox()
              .select(this.d.checked)
              .selectedColor(theme.c.accent)
              .width(18)
              .height(18)
              .onChange((v: boolean) => {
                this.d.checked = v;
              })
            Text(this.d.checkLabel).fontSize(Type.footnote).fontColor(theme.c.text2)
          }
          .width('100%')
          .onClick(() => {
            this.d.checked = !this.d.checked;
          })
        }
        Flex({ wrap: FlexWrap.Wrap, justifyContent: FlexAlign.End }) {
          Btn({ label: t('common.cancel'), kind: BtnKind.PLAIN, onTap: () => this.onDone(false) })
            .margin({ left: 8, top: 4 })
          ForEach(this.d.choiceKeys, (k: string, i: number) => {
            Btn({
              label: this.d.choiceLabels[i],
              kind: i === 0 ? BtnKind.PRIMARY : BtnKind.SECONDARY,
              onTap: () => {
                this.d.value = k;
                this.onDone(true);
              }
            })
              .margin({ left: 8, top: 4 })
          }, (k: string) => k)
        }
        .width('100%')
      } else {
        Row({ space: 10 }) {
          Blank()
          Btn({ label: t('common.cancel'), onTap: () => this.onDone(false) })
          Btn({
            label: this.d.okText.length > 0 ? this.d.okText : t('common.ok'),
            kind: this.d.danger ? BtnKind.DANGER : BtnKind.PRIMARY,
            disabled: this.d.input && this.d.value.trim().length === 0,
            onTap: () => this.onDone(true)
          })
        }
        .width('100%')
      }
    }
    .width('86%')
    .constraintSize({ maxWidth: 420 })
    .padding(20)
    .borderRadius(16)
    .backgroundColor(theme.c.surface)
    .shadow({ radius: 24, color: theme.c.shadow, offsetY: 6 })
  }
}

/** 操作菜单：手机从底部弹出，宽屏居中。 */
@ComponentV2
export struct MenuHost {
  build() {
    if (app.menu !== null) {
      Stack({ alignContent: app.wide ? Alignment.Center : Alignment.Bottom }) {
        Column()
          .width('100%')
          .height('100%')
          .backgroundColor(theme.c.scrim)
          .onClick(() => {
            app.menu = null;
          })
        Column() {
          if (app.menu.title.length > 0) {
            Text(app.menu.title)
              .fontSize(Type.footnote)
              .fontColor(theme.c.text3)
              .maxLines(2)
              .textOverflow({ overflow: TextOverflow.Ellipsis })
              .padding({ left: 20, right: 20, top: 14, bottom: 8 })
              .width('100%')
          }
          Scroll() {
            Column() {
              ForEach(app.menu.items, (it: MenuItem) => {
                Row({ space: 14 }) {
                  Icon({ d: it.icon, iconSize: 20, color: it.danger ? theme.c.danger : theme.c.text2 })
                  Text(it.label)
                    .fontSize(Type.body)
                    .fontColor(it.danger ? theme.c.danger : theme.c.text)
                    .layoutWeight(1)
                }
                .width('100%')
                .height(50)
                .padding({ left: 20, right: 20 })
                .opacity(it.disabled ? 0.4 : 1)
                .enabled(!it.disabled)
                .stateStyles({
                  pressed: { .backgroundColor(theme.c.pressed) },
                  normal: { .backgroundColor(Color.Transparent) }
                })
                .onClick(() => {
                  app.menu = null;
                  it.run();
                })
              }, (it: MenuItem) => it.label)
            }
          }
          .constraintSize({ maxHeight: app.windowHeight * 0.7 })
          .scrollBar(BarState.Off)
        }
        .width(app.wide ? 360 : '100%')
        .padding({ bottom: app.wide ? 8 : 24 })
        .borderRadius(app.wide ? 16 : { topLeft: 18, topRight: 18 })
        .backgroundColor(theme.c.surface)
        .shadow({ radius: 24, color: theme.c.shadow, offsetY: 4 })
        .transition(TransitionEffect.translate({ y: app.wide ? 0 : 300 }).combine(TransitionEffect.OPACITY).animation({ duration: 200 }))
      }
      .width('100%')
      .height('100%')
    }
  }
}

/**
 * 删除确认的说明与按钮（spec §8.3）：「移到回收站」（主）、「彻底删除」（警示色）、「取消」；
 * 用 LemuniDrive 模拟回收站的条目在「移到回收站」说明旁有「i」，网盘自带回收站没有。
 */
@ComponentV2
struct DeleteChoices {
  @Param @Require plan: DeletePlan;
  @Event onPick: (v: string | null) => void = () => {};

  build() {
    Column({ space: 14 }) {
      Column({ space: 6 }) {
        if (this.plan.showTrash) {
          Row({ space: 2 }) {
            Text(trashNote(this.plan))
              .fontSize(Type.subhead)
              .fontColor(theme.c.text2)
              .flexShrink(1)
            if (this.plan.showTip) {
              InfoTip({ text: emulatedTip(this.plan), title: t('del.tipTitle') })
            }
          }
          .width('100%')
          .alignItems(VerticalAlign.Center)
        }
        if (this.plan.showPurge || this.plan.trashOff) {
          Text(purgeNote(this.plan))
            .fontSize(Type.subhead)
            .fontColor(theme.c.text2)
            .width('100%')
        }
      }
      .width('100%')
      Column({ space: 8 }) {
        if (this.plan.showTrash) {
          Btn({ label: t('del.moveToTrash'), kind: BtnKind.PRIMARY, block: true,
            onTap: () => this.onPick(DeleteAction.TRASH) })
        }
        if (this.plan.showPurge) {
          Btn({ label: t('del.purge'), kind: BtnKind.DANGER, block: true,
            onTap: () => this.onPick(DeleteAction.PURGE) })
        }
        Btn({ label: t('common.cancel'), kind: BtnKind.PLAIN, block: true, onTap: () => this.onPick(null) })
      }
      .width('100%')
    }
    .width('100%')
  }
}
