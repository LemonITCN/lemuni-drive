package vfs_test

// 注册表级的表单检查（docs/drivers.md §3.3）：遍历全部已注册驱动，强制每个字段都有中英文说明、
// show_if 引用的字段与取值存在、由登录流程填写的字段（from_auth）不是必填、AccountField 指向
// 由登录填写的非密钥字段、登录方式（Auth.Modes）与登录方式下拉的选项一致。
// 2026-12-04 用户实测百度网盘表单后定：「i」说明不能为空，登录用不到的字段不能出现。

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/all"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// nonInteractiveModes 是登录方式下拉里不需要交互登录的选项（填好表单即可用，不在 Auth.Modes 里）。
// 新增条目必须写明原因。
var nonInteractiveModes = map[string][]string{
	// 123 云盘开放平台：client_id + client_secret 直接换 access_token，不需要用户在页面上确认。
	"pan123": {"openapi"},
}

// accountKeys 是常见的账号显示名字段：驱动有这类由登录填写的字段时必须声明 AccountField，
// 否则界面永远显示不出来（不要留永远为空的账号字段）。
var accountKeys = map[string]bool{"username": true, "user_name": true, "nickname": true, "account": true, "email": true}

var fieldTypes = map[string]bool{"text": true, "password": true, "number": true, "bool": true, "select": true, "textarea": true, "path": true}

func TestRegistryFormRules(t *testing.T) {
	ds := vfs.Drivers()
	if len(ds) < 20 {
		t.Fatalf("注册的驱动只有 %d 个，internal/drivers/all 是否漏了导入", len(ds))
	}
	for _, d := range ds {
		info := d.Info()
		t.Run(info.ID, func(t *testing.T) {
			checkDriverForm(t, d, info)
		})
	}
}

func checkDriverForm(t *testing.T, d vfs.Driver, info vfs.DriverInfo) {
	errf := func(format string, args ...any) { t.Errorf("%s: %s", info.ID, fmt.Sprintf(format, args...)) }
	if info.Name == "" || info.NameEN == "" || info.Group == "" || info.Icon == "" {
		errf("Name / NameEN / Group / Icon 不能为空")
	}
	fm := map[string]vfs.Field{}
	for _, f := range info.Fields {
		if f.Key == "" {
			errf("有字段没有 Key")
			continue
		}
		if _, dup := fm[f.Key]; dup {
			errf("字段 %s 重复", f.Key)
		}
		fm[f.Key] = f
	}
	for _, f := range info.Fields {
		where := "字段 " + f.Key
		if strings.TrimSpace(f.Label) == "" || strings.TrimSpace(f.LabelEN) == "" {
			errf("%s 缺少 Label / LabelEN", where)
		}
		if !fieldTypes[f.Type] {
			errf("%s 的类型 %q 不认识", where, f.Type)
		}
		// 「i」气泡说明：中英文都要有实际内容，不能只是重复标签。
		zh, en := strings.TrimSpace(f.Help), strings.TrimSpace(f.HelpEN)
		if utf8.RuneCountInString(zh) < 8 {
			errf("%s 的 help 为空或过短：%q", where, zh)
		}
		if len(en) < 16 {
			errf("%s 的 help_en 为空或过短：%q", where, en)
		}
		if zh == strings.TrimSpace(f.Label) || strings.EqualFold(en, strings.TrimSpace(f.LabelEN)) {
			errf("%s 的说明只是重复了标签", where)
		}
		if f.Type == "select" {
			if len(f.Options) < 2 {
				errf("%s 是下拉框但选项少于 2 个", where)
			}
			seen := map[string]bool{}
			for _, o := range f.Options {
				if seen[o.Value] {
					errf("%s 的选项 %q 重复", where, o.Value)
				}
				seen[o.Value] = true
				if strings.TrimSpace(o.Label) == "" || strings.TrimSpace(o.LabelEN) == "" {
					errf("%s 的选项 %q 缺少 Label / LabelEN", where, o.Value)
				}
			}
			if f.Default != nil && !seen[fmt.Sprint(f.Default)] {
				errf("%s 的默认值 %v 不在选项里", where, f.Default)
			}
		} else if len(f.Options) > 0 {
			errf("%s 不是下拉框却有选项", where)
		}
		if f.FromAuth && f.Required {
			errf("%s 由登录流程填写（from_auth），不能是必填", where)
		}
		// 没有交互登录的账号型驱动（BucketRoot）可以把账号 ID 字段标为 from_auth：由驱动列出存储桶后经 SaveConfig 回写。
		if f.FromAuth && info.Auth == nil && !(info.BucketRoot && f.Key == info.AccountField) {
			errf("%s 标记了 from_auth，但驱动没有交互登录，没有人会填写它", where)
		}
		for k, want := range f.ShowIf {
			ref, ok := fm[k]
			if !ok {
				errf("%s 的 show_if 引用了不存在的字段 %s", where, k)
				continue
			}
			if k == f.Key {
				errf("%s 的 show_if 引用了自己", where)
			}
			if ref.FromAuth {
				errf("%s 的 show_if 引用了登录填写的字段 %s（界面里不可见，用户无法切换）", where, k)
			}
			vals := vfs.ShowIfValues(want)
			if len(vals) == 0 {
				errf("%s 的 show_if.%s 没有取值", where, k)
			}
			for _, v := range vals {
				s := fmt.Sprint(v)
				switch ref.Type {
				case "select":
					if !hasOption(ref, s) {
						errf("%s 的 show_if.%s=%q 不是 %s 的选项", where, k, s, k)
					}
				case "bool":
					if s != "true" && s != "false" {
						errf("%s 的 show_if.%s=%q 不是布尔值", where, k, s)
					}
				}
			}
		}
	}

	// AccountField：登录填写的非密钥文本字段。
	if k := info.AccountField; k != "" {
		f, ok := fm[k]
		switch {
		case !ok:
			errf("AccountField %s 不是表单字段", k)
		case !f.FromAuth:
			errf("AccountField %s 必须是登录填写的字段（from_auth）", k)
		case f.Secret:
			errf("AccountField %s 不能是密钥字段", k)
		case f.Type != "text":
			errf("AccountField %s 必须是 text 类型", k)
		case len(f.ShowIf) > 0:
			errf("AccountField %s 不应有 show_if：所有登录方式都必须填写账号名", k)
		}
	}
	for _, f := range info.Fields {
		if f.FromAuth && !f.Secret && accountKeys[f.Key] && info.AccountField != f.Key {
			errf("字段 %s 像是账号显示名，却没有声明为 AccountField（拿不到账号名就删掉这个字段）", f.Key)
		}
	}

	// 登录方式。
	a := info.Auth
	if a == nil {
		if _, ok := d.(vfs.Authenticator); ok {
			errf("实现了 Authenticator 却没有声明 Auth")
		}
		return
	}
	if _, ok := d.(vfs.Authenticator); !ok {
		errf("声明了 Auth 却没有实现 Authenticator")
	}
	if len(a.Modes) == 0 {
		errf("Auth.Modes 为空")
	}
	modes := map[string]bool{}
	for _, m := range a.Modes {
		if modes[m] {
			errf("Auth.Modes 里 %s 重复", m)
		}
		modes[m] = true
	}
	for _, m := range a.WebViewModes {
		if !modes[m] {
			errf("WebViewModes 里的 %s 不在 Auth.Modes 里", m)
		}
	}
	// 界面动作（mode_actions）：每种登录方式都要声明，取值合法；内嵌登录页方式必须是 webview，反之亦然。
	acts := map[string]bool{}
	for _, v := range vfs.ModeActionValues {
		acts[v] = true
	}
	for _, m := range a.Modes {
		v, ok := a.ModeActions[m]
		switch {
		case !ok:
			errf("登录方式 %s 没有声明 mode_actions", m)
		case !acts[v]:
			errf("登录方式 %s 的 mode_actions %q 不认识", m, v)
		case v == vfs.ModeActionNone:
			errf("交互登录方式 %s 的 mode_actions 不能是 none", m)
		case (v == vfs.ModeActionWebView) != a.IsWebViewMode(m):
			errf("登录方式 %s 的 mode_actions=%s 与 WebViewModes 不一致", m, v)
		}
	}
	for _, m := range nonInteractiveModes[info.ID] {
		if a.ModeActions[m] != vfs.ModeActionNone {
			errf("不需要交互登录的方式 %s 的 mode_actions 必须是 none", m)
		}
	}
	for m := range a.ModeActions {
		if !modes[m] && !slices.Contains(nonInteractiveModes[info.ID], m) {
			errf("mode_actions 里的 %s 不是登录方式", m)
		}
	}
	if a.ModeField == "" {
		if len(a.Modes) != 1 {
			errf("有多种登录方式时必须声明 ModeField")
		}
		return
	}
	mf, ok := fm[a.ModeField]
	if !ok || mf.Type != "select" {
		errf("ModeField %s 必须是下拉框字段", a.ModeField)
		return
	}
	if mf.FromAuth || len(mf.ShowIf) > 0 {
		errf("登录方式字段 %s 必须始终可见", a.ModeField)
	}
	extra := map[string]bool{}
	for _, m := range nonInteractiveModes[info.ID] {
		extra[m] = true
	}
	for _, m := range a.Modes {
		if !hasOption(mf, m) {
			errf("登录方式 %s 不在 %s 的选项里", m, a.ModeField)
		}
	}
	for _, o := range mf.Options {
		if !modes[o.Value] && !extra[o.Value] {
			errf("%s 的选项 %s 不在 Auth.Modes 里（不需要交互登录的方式要登记在 nonInteractiveModes）", a.ModeField, o.Value)
		}
	}
	// 每个选项都要在 help 里说明（至少出现选项的中文名或其主要部分）。
	for _, o := range mf.Options {
		if !mentions(mf.Help, o.Label) {
			errf("%s 的 help 没有说明选项「%s」", a.ModeField, o.Label)
		}
	}
}

func hasOption(f vfs.Field, v string) bool {
	for _, o := range f.Options {
		if o.Value == v {
			return true
		}
	}
	return false
}

// mentions 判断说明里是否提到了某个选项：选项名去掉括号里的补充后出现在说明里即可。
func mentions(help, label string) bool {
	name := label
	for _, sep := range []string{"（", "("} {
		if i := strings.Index(name, sep); i > 0 {
			name = name[:i]
		}
	}
	name = strings.TrimSpace(name)
	return name == "" || strings.Contains(help, name)
}
