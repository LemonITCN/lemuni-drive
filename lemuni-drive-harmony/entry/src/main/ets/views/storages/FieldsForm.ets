import { app, MenuItem } from '../../model/AppModel';
import { FormValues, isSecretSet, visibleFields } from '../../core/DriverForm';
import { pick, t } from '../../core/I18n';
import { Field, FieldOption } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Field2, SwitchRow } from '../../components/Controls';

/**
 * 按服务端给的字段声明（vfs.Field）渲染表单，不为某个驱动写死字段（spec §6）。
 * 密钥字段只写不读：已设置时显示「已设置，留空保持不变」；高级字段折叠在「高级选项」里。
 */
@ComponentV2
export struct FieldsForm {
  @Param @Require fields: Field[];
  @Param @Require values: FormValues;
  @Param errors: Record<string, string> = {};
  /** 编辑时服务端返回的原配置（判断密钥是否已设置） */
  @Param original: Record<string, Object> | undefined = undefined;
  /** 隐藏由交互授权得到的字段（扫码后自动写入） */
  @Param hideFromAuth: boolean = true;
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
    const h = pick(f.help, f.help_en);
    if (f.secret && this.original !== undefined && isSecretSet(this.original[f.key])) {
      return t('form.secretSet') + (h.length > 0 ? '  ' + h : '');
    }
    return h;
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
    const items = (f.options ?? []).map((o: FieldOption) => new MenuItem(pick(o.label, o.label_en),
      o.value === this.values[f.key] ? Icons.check : '', () => this.onChange(f.key, o.value)));
    app.showMenu(pick(f.label, f.label_en), items);
  }

  @Builder
  fieldView(f: Field) {
    if (f.type === 'bool') {
      SwitchRow({
        label: pick(f.label, f.label_en),
        help: this.helpText(f),
        value: this.values[f.key] === 'true',
        onChange: (v: boolean) => this.onChange(f.key, v ? 'true' : 'false')
      })
    } else if (f.type === 'select') {
      Column({ space: 6 }) {
        Row({ space: 2 }) {
          Text(pick(f.label, f.label_en)).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
          if (f.required) {
            Text('*').fontSize(Type.footnote).fontColor(theme.c.danger)
          }
        }
        Row() {
          Text(this.optionLabel(f, this.values[f.key] ?? ''))
            .fontSize(Type.callout)
            .fontColor(theme.c.text)
            .layoutWeight(1)
            .maxLines(1)
          Icon({ d: Icons.chevronDown, iconSize: 16, color: theme.c.text3, weight: 2 })
        }
        .width('100%')
        .height(42)
        .padding({ left: 14, right: 12 })
        .borderRadius(10)
        .backgroundColor(theme.c.soft)
        .onClick(() => this.chooseOption(f))
        if (this.helpText(f).length > 0) {
          Text(this.helpText(f)).fontSize(Type.caption).fontColor(theme.c.text3)
        }
      }
      .alignItems(HorizontalAlign.Start)
      .width('100%')
    } else {
      Field2({
        label: pick(f.label, f.label_en),
        value: this.values[f.key] ?? '',
        placeholder: f.placeholder ?? '',
        password: f.secret === true || f.type === 'password',
        multiline: f.type === 'textarea',
        numeric: f.type === 'number',
        mono: f.type === 'path' || f.secret === true,
        required: f.required === true,
        help: this.helpText(f),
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
