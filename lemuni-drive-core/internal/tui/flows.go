package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ---------- 驱动表单 ----------

// FormOptions 是驱动表单选项。
type FormOptions struct {
	// Existing 是编辑时的当前配置（密钥字段为 {"set": true}）；新建时为 nil。
	Existing map[string]any
	// Preset 是命令行已经给出的值，这些字段不再询问。
	Preset map[string]any
	// Advanced 为真时不询问直接填写高级选项；为假时先问要不要填。
	Advanced bool
}

// fieldLabel 按语言取字段名。
func (u *UI) fieldLabel(f vfs.Field) string {
	if u.lang == LangEN && f.LabelEN != "" {
		return f.LabelEN
	}
	return f.Label
}

func (u *UI) fieldHelp(f vfs.Field) string {
	if u.lang == LangEN && f.HelpEN != "" {
		return f.HelpEN
	}
	return f.Help
}

// FieldShown 判断字段在当前配置下是否显示（ShowIf）。
func FieldShown(f vfs.Field, cfg map[string]any) bool {
	for k, want := range f.ShowIf {
		hit := false
		for _, w := range vfs.ShowIfValues(want) {
			if fmt.Sprint(cfg[k]) == fmt.Sprint(w) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// TerminalOptions 返回终端里可选的选项：登录方式字段去掉需要内嵌浏览器的方式（AuthInfo.WebViewModes），
// 命令行与交互菜单没有办法显示别人的登录页，只保留扫码、粘贴 Cookie / 令牌、开放平台等方式。
func TerminalOptions(d *vfs.DriverInfo, f vfs.Field) []vfs.Option {
	if d == nil || d.Auth == nil || len(d.Auth.WebViewModes) == 0 || f.Key != d.Auth.ModeField {
		return f.Options
	}
	out := make([]vfs.Option, 0, len(f.Options))
	for _, op := range f.Options {
		if !d.Auth.IsWebViewMode(op.Value) {
			out = append(out, op)
		}
	}
	if len(out) == 0 {
		return f.Options
	}
	return out
}

func isSecretSet(v any) bool {
	m, ok := v.(map[string]any)
	return ok && m["set"] != nil
}

// DriverForm 按驱动字段逐项询问配置（spec §5.1：密码类字段隐藏输入）。返回要提交的配置：
// 新建时是完整配置；编辑时只包含改动过的字段（密钥字段留空表示保持原值）。
func (u *UI) DriverForm(d *vfs.DriverInfo, o FormOptions) (map[string]any, error) {
	editing := o.Existing != nil
	cur := map[string]any{}
	for k, v := range o.Existing {
		cur[k] = v
	}
	for k, v := range o.Preset {
		cur[k] = v
	}
	out := map[string]any{}
	for k, v := range o.Preset {
		out[k] = v
	}
	endpointChanged := false
	for k := range o.Preset {
		for _, f := range d.Fields {
			if f.Key == k && f.Endpoint && editing && fmt.Sprint(o.Existing[k]) != fmt.Sprint(o.Preset[k]) {
				endpointChanged = true
			}
		}
	}
	ask := func(f vfs.Field) error {
		if _, done := o.Preset[f.Key]; done || f.FromAuth || !FieldShown(f, cur) {
			return nil
		}
		label := u.fieldLabel(f)
		if h := u.fieldHelp(f); h != "" {
			u.Println(u.Dim("  " + Sanitize(h)))
		}
		old, hasOld := cur[f.Key]
		if !hasOld {
			old = f.Default
		}
		var val any
		switch {
		case f.Secret || f.Type == "password":
			req := f.Required && (!editing || endpointChanged || !isSecretSet(old))
			p := label
			if editing && isSecretSet(old) {
				if endpointChanged {
					p += u.T("（地址已修改，必须重新输入）", " (address changed, re-enter)")
				} else {
					p += u.T("（留空保持原值）", " (leave empty to keep)")
				}
			}
			s, err := u.Input(p, InputOptions{Secret: true, Required: req})
			if err != nil {
				return err
			}
			if s == "" {
				return nil
			}
			val = s
		case f.Type == "bool":
			def := false
			switch v := old.(type) {
			case bool:
				def = v
			case string:
				def = v == "true"
			}
			b, err := u.Confirm(label, def)
			if err != nil {
				return err
			}
			val = b
		case f.Type == "select" && len(f.Options) > 0:
			opts := TerminalOptions(d, f)
			items := make([]Item, len(opts))
			def := 0
			for i, op := range opts {
				l := op.Label
				if u.lang == LangEN && op.LabelEN != "" {
					l = op.LabelEN
				}
				items[i] = Item{Label: l, Hint: op.Value}
				if fmt.Sprint(old) == op.Value {
					def = i
				}
			}
			i, err := u.Select(label, items, def)
			if err != nil {
				return err
			}
			val = opts[i].Value
		case f.Type == "number":
			def := ""
			if old != nil && fmt.Sprint(old) != "" {
				def = fmt.Sprint(old)
			}
			s, err := u.Input(label, InputOptions{Default: def, Required: f.Required, Validate: func(s string) error {
				if s == "" {
					return nil
				}
				if _, err := strconv.ParseFloat(s, 64); err != nil {
					return errors.New(u.T("请输入数字", "Please enter a number"))
				}
				return nil
			}})
			if err != nil {
				return err
			}
			if s == "" {
				return nil
			}
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				val = n
			} else {
				fv, _ := strconv.ParseFloat(s, 64)
				val = fv
			}
		default:
			def := ""
			if old != nil && !isSecretSet(old) {
				def = fmt.Sprint(old)
			}
			if f.Placeholder != "" && def == "" {
				label += " " + u.Dim("("+Sanitize(f.Placeholder)+")")
			}
			s, err := u.Input(label, InputOptions{Default: def, Required: f.Required})
			if err != nil {
				return err
			}
			if s == "" && !hasOld {
				return nil
			}
			val = s
		}
		if editing && !f.Secret && fmt.Sprint(o.Existing[f.Key]) == fmt.Sprint(val) {
			cur[f.Key] = val
			return nil
		}
		if editing && f.Endpoint {
			endpointChanged = true
		}
		cur[f.Key] = val
		out[f.Key] = val
		return nil
	}
	var adv []vfs.Field
	for _, f := range d.Fields {
		if f.Advanced {
			adv = append(adv, f)
			continue
		}
		if err := ask(f); err != nil {
			return nil, err
		}
	}
	if len(adv) > 0 {
		want := o.Advanced
		if !want {
			var err error
			want, err = u.Confirm(u.T("设置高级选项？", "Configure advanced options?"), false)
			if err != nil {
				return nil, err
			}
		}
		if want {
			for _, f := range adv {
				if err := ask(f); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// ---------- 交互授权（扫码 / 设备码 / 验证码） ----------

// RunLogin 走一次存储的交互授权（spec §5.1：扫码类在终端画二维码并轮询）。id 为 0 时是未保存的新存储
// （driver + cfg），成功后返回授权会话，添加存储时作为 auth_session 提交。
func (u *UI) RunLogin(ctx context.Context, c *cliclient.Client, id int64, driver string, cfg map[string]any) (string, error) {
	st, err := c.StartLogin(ctx, id, driver, cfg)
	if err != nil {
		return "", err
	}
	session := st.Session
	lastQR, lastStatus, lastURL := "", "", ""
	step := st.Step
	for {
		switch step.Kind {
		case "done":
			u.OK(u.T("授权成功。", "Authorized."))
			return session, nil
		case "failed":
			msg := step.Message
			if msg == "" {
				msg = u.T("授权失败", "Authorization failed")
			}
			return "", errors.New(msg)
		case "expired":
			again, err := u.Confirm(u.T("二维码 / 授权码已过期，重新获取？", "The code has expired. Get a new one?"), true)
			if err != nil || !again {
				return "", errors.New(u.T("授权已过期", "authorization expired"))
			}
			st, err = c.StartLogin(ctx, id, driver, cfg)
			if err != nil {
				return "", err
			}
			session, step, lastQR, lastStatus, lastURL = st.Session, st.Step, "", "", ""
			continue
		case "input":
			inputs := map[string]string{}
			if step.Message != "" {
				u.Println(Sanitize(step.Message))
			}
			for _, f := range step.Fields {
				s, err := u.Input(u.fieldLabel(f), InputOptions{Secret: f.Secret || f.Type == "password", Required: f.Required})
				if err != nil {
					return "", err
				}
				inputs[f.Key] = s
			}
			ns, err := c.PollLogin(ctx, id, session, inputs)
			if err != nil {
				return "", err
			}
			step = ns.Step
			continue
		case "qrcode", "url":
			if step.Kind == "qrcode" && step.QRContent != "" && step.QRContent != lastQR {
				lastQR = step.QRContent
				u.ShowQR(step.QRContent)
			} else if step.Kind == "qrcode" && step.QRContent == "" && step.QRImage != "" && step.QRImage != lastQR {
				lastQR = step.QRImage
				if err := u.ShowQRImage(step.QRImage); err != nil {
					u.Println(u.Yellow(u.T("无法在终端显示这张二维码：", "Cannot show this QR code here: ") + err.Error()))
				}
			}
			if step.URL != "" && step.URL != lastURL {
				lastURL = step.URL
				u.Println(u.T("链接：", "Link: ") + Sanitize(step.URL))
				if step.UserCode != "" {
					u.Println(u.T("授权码：", "Code: ") + u.Bold(Sanitize(step.UserCode)))
				}
			}
			if s := step.Status + "|" + step.Message; s != lastStatus {
				lastStatus = s
				msg := step.Message
				switch step.Status {
				case "scanned":
					msg = u.T("已扫码，请在手机上确认", "Scanned, please confirm on your phone")
				case "waiting_scan":
					if msg == "" {
						msg = u.T("等待扫码", "Waiting for scan")
					}
				}
				if msg != "" {
					u.Println(u.Dim(Sanitize(msg) + u.T("（Esc 取消）", " (Esc to cancel)")))
				}
			}
		default:
			return "", fmt.Errorf("%s：%s", u.T("未知的授权步骤", "unknown auth step"), step.Kind)
		}
		wait := step.PollAfter
		switch {
		case wait <= 0:
			wait = 2 * time.Second
		case wait < 200*time.Millisecond:
			wait = 200 * time.Millisecond
		}
		if wait > 10*time.Second {
			wait = 10 * time.Second
		}
		if err := u.WaitOrCancel(ctx, wait); err != nil {
			return "", err
		}
		ns, err := c.PollLogin(ctx, id, session, nil)
		if err != nil {
			return "", err
		}
		step = ns.Step
	}
}

// WaitOrCancel 等 d；期间按 Esc / q 返回 ErrBack，Ctrl+C 返回 ErrInterrupt。编号模式下直接等待。
func (u *UI) WaitOrCancel(ctx context.Context, d time.Duration) error {
	if !u.ansi {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
	restore := u.enterRaw()
	defer restore()
	deadline := time.Now().Add(d)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b, ok, eof := u.readByte(min(left, 200*time.Millisecond))
		if eof {
			return ErrInterrupt
		}
		if !ok {
			continue
		}
		switch b {
		case 3:
			return ErrInterrupt
		case 'q', 'Q':
			return ErrBack
		case 0x1b:
			// 单独的 Esc；方向键序列忽略
			if n, ok2, _ := u.readByte(u.escWait); ok2 {
				if n == '[' || n == 'O' {
					_, _, _ = u.readByte(u.escWait)
					continue
				}
			}
			return ErrBack
		}
	}
}

// ---------- 对外服务初始化 ----------

// ServerSetup 首次打开对外服务时创建管理员并绑定两步验证（spec §10.3）：设置用户名与密码（隐藏输入两次）、
// 在终端显示 TOTP 二维码与密钥、输入验证码确认、显示恢复码。
func (u *UI) ServerSetup(ctx context.Context, c *cliclient.Client) error {
	u.Println(u.Bold(u.T("初始化对外服务：创建管理员账号并绑定两步验证", "Set up remote access: create the admin account and bind two-step verification")))
	name, err := u.Input(u.T("管理员用户名", "Admin username"), InputOptions{Default: "admin", Required: true})
	if err != nil {
		return err
	}
	var pw string
	for {
		p1, err := u.Input(u.T("密码（至少 10 位）", "Password (10+ characters)"), InputOptions{Secret: true, Required: true})
		if err != nil {
			return err
		}
		p2, err := u.Input(u.T("再输入一次密码", "Repeat password"), InputOptions{Secret: true, Required: true})
		if err != nil {
			return err
		}
		if p1 != p2 {
			u.Println(u.Yellow(u.T("两次输入的密码不一致，请重新输入。", "Passwords do not match, try again.")))
			continue
		}
		pw = p1
		break
	}
	res, err := c.Setup(ctx, name, pw)
	if err != nil {
		return err
	}
	u.Println(u.T("用身份验证器 App（Google Authenticator、Microsoft Authenticator、1Password 等）扫描二维码：",
		"Scan this QR code with an authenticator app (Google Authenticator, Microsoft Authenticator, 1Password, ...):"))
	u.ShowQR(res.OTPAuthURI)
	u.Println(u.T("无法扫码时手动输入密钥：", "Or enter this key manually: ") + u.Bold(groupKey(res.Secret)))
	for i := 0; ; i++ {
		code, err := u.Input(u.T("输入 App 上显示的 6 位验证码", "Enter the 6-digit code from the app"), InputOptions{Required: true, Validate: func(s string) error {
			if len(s) != 6 || strings.Trim(s, "0123456789") != "" {
				return errors.New(u.T("验证码是 6 位数字", "The code has 6 digits"))
			}
			return nil
		}})
		if err != nil {
			u.Println(u.Yellow(u.T("管理员已创建但两步验证还没有绑定：稍后用 lemuni-drive user reset-totp "+name+" 重新绑定，或在网页上首次登录时绑定。",
				"The admin was created but two-step verification is not bound yet; bind it at first web login or with lemuni-drive user reset-totp "+name+".")))
			return err
		}
		codes, err := c.SetupConfirm(ctx, res.UserID, code)
		if err != nil {
			if cliclient.IsCode(err, "bad_code") && i < 4 {
				u.Println(u.Yellow(u.T("验证码不正确，请核对手机时间后重试。", "Wrong code; check the phone clock and try again.")))
				continue
			}
			return err
		}
		u.OK(u.T("两步验证已绑定。", "Two-step verification is bound."))
		u.Println(u.T("恢复码（每个只能用一次，手机丢失时用来登录；请抄在安全的地方，只显示这一次）：",
			"Recovery codes (each works once; store them safely, shown only once):"))
		for _, rc := range codes {
			u.Println("  " + Sanitize(rc))
		}
		return nil
	}
}

func groupKey(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ---------- 状态 ----------

// Status 是守护进程概况（status 命令与菜单「概况」共用）。
type Status struct {
	Running  bool                 `json:"running"`
	Version  string               `json:"version,omitempty"`
	OS       string               `json:"os,omitempty"`
	DataDir  string               `json:"data_dir"`
	Storages []engine.StorageInfo `json:"storages"`
	Remotes  int                  `json:"remotes"`
	Mounts   []cliclient.Mount    `json:"mounts"`
	Server   map[string]any       `json:"server,omitempty"`
	Tasks    map[string]int       `json:"tasks"`
	Update   map[string]any       `json:"update,omitempty"`
	Errors   map[string]string    `json:"errors,omitempty"`
}

// CollectStatus 读取概况（各部分失败时记在 Errors 里，不中断）。
func CollectStatus(ctx context.Context, c *cliclient.Client) (*Status, error) {
	st := &Status{DataDir: c.Dir.Root, Tasks: map[string]int{}, Errors: map[string]string{}}
	info, err := c.Info(ctx)
	if err != nil {
		if errors.Is(err, cliclient.ErrNotRunning) {
			return st, nil
		}
		return st, err
	}
	st.Running, st.Version, st.OS = true, info.Version, info.OS+"/"+info.Arch
	if list, err := c.Storages(ctx); err == nil {
		st.Storages = list
	} else {
		st.Errors["storages"] = cliclient.Message(err)
	}
	if rs, err := c.Remotes(ctx); err == nil {
		st.Remotes = len(rs)
	}
	if info.Has("mounts") {
		if ms, err := c.Mounts(ctx); err == nil {
			st.Mounts = ms
		} else {
			st.Errors["mounts"] = cliclient.Message(err)
		}
	}
	var srv map[string]any
	if err := c.Call(ctx, "GET", "/server", nil, nil, &srv); err == nil {
		delete(srv, "setup_token")
		st.Server = srv
	}
	var tasks cliclient.Page[engine.Task]
	if err := c.Call(ctx, "GET", "/tasks", map[string][]string{"limit": {"1000"}}, nil, &tasks); err == nil {
		for _, t := range tasks.Items {
			st.Tasks[t.State]++
		}
	}
	var up map[string]any
	if err := c.Call(ctx, "GET", "/update", nil, nil, &up); err == nil {
		st.Update = up
	}
	if len(st.Errors) == 0 {
		st.Errors = nil
	}
	return st, nil
}

// PrintStatus 输出概况。
func (u *UI) PrintStatus(st *Status) {
	if !st.Running {
		u.Println(u.T("守护进程：", "Daemon: ") + u.Yellow(u.T("未运行", "not running")))
		u.Println(u.T("数据目录：", "Data dir: ") + Sanitize(st.DataDir))
		return
	}
	u.Println(u.T("守护进程：", "Daemon: ") + u.Green(u.T("运行中", "running")) + "  " + Sanitize(st.Version) + "  " + st.OS)
	u.Println(u.T("数据目录：", "Data dir: ") + Sanitize(st.DataDir))
	bad := 0
	for _, s := range st.Storages {
		if s.Status != "" && s.Status != "ok" {
			bad++
		}
	}
	line := fmt.Sprintf(u.T("存储：%d 个", "Storages: %d"), len(st.Storages))
	if bad > 0 {
		line += "  " + u.Yellow(fmt.Sprintf(u.T("%d 个需要处理", "%d need attention"), bad))
	}
	if st.Remotes > 0 {
		line += fmt.Sprintf(u.T("  远程服务器：%d 个", "  Remote servers: %d"), st.Remotes)
	}
	u.Println(line)
	mounted := 0
	for _, m := range st.Mounts {
		if m.State == "mounted" {
			mounted++
		}
	}
	u.Println(fmt.Sprintf(u.T("挂载：%d 个（已挂载 %d）", "Mounts: %d (%d mounted)"), len(st.Mounts), mounted))
	if st.Server != nil {
		on, _ := st.Server["running"].(bool)
		s := u.T("关闭", "off")
		if on {
			s = u.Green(u.T("开启", "on")) + "  " + Sanitize(fmt.Sprint(st.Server["listen"]))
			if pu, _ := st.Server["public_url"].(string); pu != "" {
				s += "  " + Sanitize(pu)
			}
		}
		if e, _ := st.Server["error"].(string); e != "" {
			s += "  " + u.Red(Sanitize(e))
		}
		u.Println(u.T("对外服务：", "Remote access: ") + s)
	}
	u.Println(fmt.Sprintf(u.T("传输任务：运行中 %d，排队 %d，失败 %d", "Transfers: %d running, %d queued, %d failed"),
		st.Tasks["running"], st.Tasks["queued"], st.Tasks["failed"]))
	if st.Update != nil {
		if av, _ := st.Update["available"].(bool); av {
			u.Println(u.Yellow(fmt.Sprintf(u.T("有新版本：%v（lemuni-drive update）", "Update available: %v (lemuni-drive update)"), st.Update["latest"])))
		}
	}
	for k, v := range st.Errors {
		u.Println(u.Red(k + ": " + Sanitize(v)))
	}
}
