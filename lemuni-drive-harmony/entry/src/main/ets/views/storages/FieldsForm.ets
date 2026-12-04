import { app, MenuItem } from '../../model/AppModel';
import { CLIENT_WEBVIEW, FormValues, helpOf, isSecretSet, modeOptions, visibleFields } from '../../core/DriverForm';
import { isZh, pick, t } from '../../core/I18n';
import { DriverAuth, Field, FieldOption } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { emptyBuilder, Field2, FieldLabel, SwitchRow } from '../../components/Controls';

/**
 * 按服务端给的字段声明（vfs.Field）渲染表单，不为某个驱动写死字段（spec §6）。
 * - from_auth 字段（Cookie、令牌、账号名）不画输入框，由登录流程写入（docs/drivers.md §3.3）；
 * - 每个字段的说明放在标签旁的「i」气泡里（英文界面用 help_en），没有说明的字段不显示「i」；
 * - 登录方式下拉（auth.mode_field）右边放调用方给的登录按钮与状态（modeSlot），窄屏时状态放在下一行（modeBelow）；
 * - 密钥字段只写不读：已设置时占位文字提示「已设置，留空保持不变」；高级字段折叠在「高级选项」里。
 */
@ComponentV2
export struct FieldsForm {
  @Param @Require fields: Field[];
  @Param @Require values: FormValues;
  @Param errors: Record<string, string> = {};
  /** 编辑时服务端返回的原配置（判断密钥是否已设置） */
  @Param original: Record<string, Object> | undefined = undefined;
  /** 隐藏由交互授权得到的字段（存储表单一律隐藏；登录步骤里要用户填的字段不隐藏） */
  @Param hideFromAuth: boolean = true;
  /** 驱动的授权声明：登录方式字段旁边放登录按钮、按本端能力过滤 webview 方式 */
  @Param auth: DriverAuth | null = null;
  @BuilderParam modeSlot: () => void = emptyBuilder;
  @BuilderParam modeBelow: () => void = emptyBuilder;
  @Event onChange: (key: string, value: string) => void = () => {};
  @Local showAdvanced: boolean = false;

  private shown(advanced: boolean): Field[] {
    return visibleFields(this.fields, this.values).filter((f: Field) =>
    (f.advanced === true) === advanced && !(this.hideFromAuth && f.from_auth === true));
  }

  private hasAdvanced(): boolean {
    return this.shown(true).length > 0;
  }

  private errorText(f: Field): string {
    const e = this.errors[f.key];
    if (e === undefined) {
      return '';
    }
    return t('form.err.' + e);
  }

  private helpText(f: Field): string {
    return helpOf(f, !isZh());
  }

  private placeholder(f: Field): string {
    if (f.secret === true && this.original !== undefined && isSecretSet(this.original[f.key])) {
      return t('form.secretSet');
    }
    return f.placeholder ?? '';
  }

  private isModeField(f: Field): boolean {
    return this.auth !== null && (this.auth.mode_field ?? '') === f.key;
  }

  private options(f: Field): FieldOption[] {
    return modeOptions(f, this.auth, CLIENT_WEBVIEW);
  }

  private optionLabel(f: Field, v: string): string {
    const opts = f.options ?? [];
    for (let i = 0; i < opts.length; i++) {
      if (opts[i].value === v) {
        return pick(opts[i].label, opts[i].label_en);
      }
    }
    return v;
  }

  private chooseOption(f: Field): void {
    const items = this.options(f).map((o: FieldOption) => new MenuItem(pick(o.label, o.label_en),
      o.value === this.values[f.key] ? Icons.check : '', () => this.onChange(f.key, o.value)));
    app.showMenu(pick(f.label, f.label_en), items);
  }

  @Builder
  selectBox(f: Field, inRow: boolean) {
    Row() {
      Text(this.optionLabel(f, this.values[f.key] ?? ''))
        .fontSize(Type.callout)
        .fontColor(theme.c.text)
        .layoutWeight(1)
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
      Icon({ d: Icons.chevronDown, iconSize: 16, color: theme.c.text3, weight: 2 })
    }
    .width(inRow ? undefined : '100%')
    .layoutWeight(inRow ? 1 : 0)
    .height(42)
    .padding({ left: 14, right: 12 })
    .borderRadius(10)
    .backgroundColor(theme.c.soft)
    .accessibilityText(pick(f.label, f.label_en))
    .onClick(() => this.chooseOption(f))
  }

  @Builder
  fieldView(f: Field) {
    if (f.type === 'bool') {
      SwitchRow({
        label: pick(f.label, f.label_en),
        help: this.helpText(f),
        tip: true,
        value: this.values[f.key] === 'true',
        onChange: (v: boolean) => this.onChange(f.key, v ? 'true' : 'false')
      })
    } else if (f.type === 'select') {
      Column({ space: 6 }) {
        FieldLabel({ label: pick(f.label, f.label_en), required: f.required === true, help: this.helpText(f) })
        if (this.isModeField(f)) {
          Row({ space: 10 }) {
            this.selectBox(f, true)
            this.modeSlot()
          }
          .width('100%')
          this.modeBelow()
        } else {
          this.selectBox(f, false)
        }
        if (this.errorText(f).length > 0) {
          Text(this.errorText(f)).fontSize(Type.caption).fontColor(theme.c.danger)
        }
      }
      .alignItems(HorizontalAlign.Start)
      .width('100%')
    } else {
      Field2({
        label: pick(f.label, f.label_en),
        value: this.values[f.key] ?? '',
        placeholder: this.placeholder(f),
        password: f.secret === true || f.type === 'password',
        multiline: f.type === 'textarea',
        numeric: f.type === 'number',
        mono: f.type === 'path' || f.secret === true,
        required: f.required === true,
        help: this.helpText(f),
        tip: true,
        error: this.errorText(f),
        onChange: (v: string) => this.onChange(f.key, v)
      })
    }
  }

  build() {
    Column({ space: 16 }) {
      ForEach(this.shown(false), (f: Field) => {
        this.fieldView(f)
      }, (f: Field) => f.key)
      if (this.hasAdvanced()) {
        Row({ space: 6 }) {
          Icon({ d: this.showAdvanced ? Icons.chevronDown : Icons.chevronRight, iconSize: 15, color: theme.c.text2, weight: 2 })
          Text(t('form.advanced')).fontSize(Type.footnote).fontColor(theme.c.text2)
        }
        .onClick(() => {
          this.showAdvanced = !this.showAdvanced;
        })
        if (this.showAdvanced) {
          ForEach(this.shown(true), (f: Field) => {
            this.fieldView(f)
          }, (f: Field) => 'a:' + f.key)
        }
      }
    }
    .width('100%')
    .alignItems(HorizontalAlign.Start)
  }
}
