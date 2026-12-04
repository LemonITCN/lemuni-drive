package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// ---------- 7 MCP ----------

func (m *Menu) mcp() error {
	var list []cliclient.Token
	return m.loop(func() string { return "MCP" }, func() ([]Item, error) {
		var pg cliclient.Page[cliclient.Token]
		if err := m.call(http.MethodGet, "/me/tokens", nil, nil, &pg); err != nil {
			return nil, err
		}
		list = pg.Items
		items := []Item{{Label: m.t("新建令牌", "New token")}, {Label: m.t("本机 AI 接入配置（不用令牌）", "Local AI client setup (no token)")}}
		for _, t := range list {
			h := t.TokenHint
			if !t.Revoked.IsZero() {
				h += "  " + m.t("已吊销", "revoked")
			} else if t.Expired {
				h += "  " + m.t("已过期", "expired")
			} else if !t.Expires.IsZero() {
				h += "  " + m.t("到期 ", "expires ") + Time(t.Expires)
			}
			items = append(items, Item{Label: t.Name, Hint: h})
		}
		return items, nil
	}, func(i int) error {
		switch i {
		case 0:
			_, err := m.u.CreateToken(m.ctx, m.c, m.h.Exe, m.h.DataDir)
			if err != nil {
				return err
			}
			return m.pause()
		case 1:
			m.u.PrintSnippets(cliclient.Snippets(cliclient.SnippetInput{Exe: m.h.Exe, DataDir: m.h.DataDir}))
			m.u.Println(m.u.Dim(m.t("本机接入以「本机默认 AI 权限」运行（设置里可改）；要限定范围请新建令牌。",
				"Local access uses the default local AI permissions (see settings); create a token to narrow it.")))
			return m.pause()
		}
		t := list[i-2]
		ok, err := m.u.Confirm(fmt.Sprintf(m.t("吊销令牌 %s？使用它的 AI 客户端会立即失去访问权限。", "Revoke token %s? AI clients using it lose access immediately."), t.Name), false)
		if err != nil || !ok {
			return err
		}
		if err := m.call(http.MethodDelete, "/me/tokens/"+strconv.FormatInt(t.ID, 10), nil, nil, nil); err != nil {
			return err
		}
		m.u.OK(m.t("已吊销", "Revoked"))
		return m.pause()
	})
}

// PrintSnippets 输出各 AI 客户端的接入片段。
func (u *UI) PrintSnippets(list []cliclient.Snippet) {
	for _, s := range list {
		u.Println(u.Bold(s.Client) + "  " + u.Dim(Sanitize(s.Where)))
		u.Println(s.Text)
		u.Println("")
	}
}

// CreateToken 交互式新建 MCP 令牌并输出各 AI 客户端的接入片段（菜单与 token create 共用）。
func (u *UI) CreateToken(ctx context.Context, c *cliclient.Client, exe, dataDir string) (*cliclient.CreatedToken, error) {
	name, err := u.Input(u.T("令牌名称（如 claude-code）", "Token name (e.g. claude-code)"), InputOptions{Required: true})
	if err != nil {
		return nil, err
	}
	var scope engine.TokenScope
	m := &Menu{u: u, c: c, ctx: ctx}
	for {
		path, err := u.Input(u.T("可访问的路径（/ 表示全部存储；如 /oss-prod/releases）", "Path the AI may access (/ = everything)"), InputOptions{Default: "/", Required: true})
		if err != nil {
			return nil, err
		}
		perm, err := m.choosePerm()
		if err != nil {
			return nil, err
		}
		var p engine.Perm
		if err := p.UnmarshalJSON([]byte(strconv.Quote(perm))); err != nil {
			return nil, err
		}
		scope.Storages = append(scope.Storages, engine.PathGrant{Path: path, Perm: p})
		more, err := u.Confirm(u.T("再添加一条路径？", "Add another path?"), false)
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
	}
	if scope.Manage, err = u.Confirm(u.T("允许管理（增删改存储、挂载、定时任务）？", "Allow management (storages, mounts, jobs)?"), false); err != nil {
		return nil, err
	}
	if scope.Purge, err = u.Confirm(u.T("允许永久删除（跳过回收站）？", "Allow permanent deletion (bypass trash)?"), false); err != nil {
		return nil, err
	}
	host, err := u.Input(u.T("允许读写的本机目录（本机文件桥，逗号分隔，留空表示不允许）", "Local folders for the host file bridge (comma separated, empty = none)"), InputOptions{})
	if err != nil {
		return nil, err
	}
	for _, h := range splitList(host) {
		scope.HostPaths = append(scope.HostPaths, engine.PathGrant{Path: ExpandHome(h), Perm: engine.PermWrite})
	}
	exp := []Item{{Label: u.T("90 天", "90 days")}, {Label: u.T("30 天", "30 days")}, {Label: u.T("1 年", "1 year")}, {Label: u.T("永不过期", "Never")}}
	ei, err := u.Select(u.T("有效期", "Expires"), exp, 0)
	if err != nil {
		return nil, err
	}
	in := map[string]any{"name": name, "scope": scope}
	switch ei {
	case 1:
		in["expires_at"] = time.Now().Add(30 * 24 * time.Hour).UTC()
	case 2:
		in["expires_at"] = time.Now().Add(365 * 24 * time.Hour).UTC()
	case 3:
		in["never_expire"] = true
	}
	var out cliclient.CreatedToken
	if err := c.Call(ctx, http.MethodPost, "/me/tokens", nil, in, &out); err != nil {
		return nil, err
	}
	u.ShowToken(&out, exe, dataDir, "")
	return &out, nil
}

// ShowToken 输出新令牌（只显示这一次）与接入片段；publicURL 非空时另给远程 HTTP 接入。
func (u *UI) ShowToken(t *cliclient.CreatedToken, exe, dataDir, publicURL string) {
	u.OK(u.T("令牌已创建（只显示这一次，请立即保存）：", "Token created (shown only once, save it now):"))
	u.Println(u.Bold(t.Token))
	u.Println("")
	u.PrintSnippets(cliclient.Snippets(cliclient.SnippetInput{Exe: exe, DataDir: dataDir, Token: t.Token}))
	if publicURL != "" {
		u.Println(u.Bold(u.T("远程接入（对外服务）", "Remote access (HTTP)")))
		u.PrintSnippets(cliclient.Snippets(cliclient.SnippetInput{URL: strings.TrimRight(publicURL, "/") + "/mcp", Token: t.Token}))
	}
}

// ---------- 8 远程服务器 ----------

func (m *Menu) remotes() error {
	var list []store.Remote
	return m.loop(func() string { return m.t("远程服务器", "Remote servers") }, func() ([]Item, error) {
		var err error
		if list, err = m.c.Remotes(m.ctx); err != nil {
			return nil, err
		}
		items := []Item{{Label: m.t("添加服务器", "Add server")}}
		for _, r := range list {
			items = append(items, Item{Label: r.Name, Hint: r.URL + "  " + r.Status})
		}
		return items, nil
	}, func(i int) error {
		if i == 0 {
			if _, err := m.u.AddRemote(m.ctx, m.c, api.RemoteInput{}); err != nil {
				return err
			}
			return m.pause()
		}
		r := list[i-1]
		acts := []Item{{Label: m.t("重新登录", "Sign in again")}, {Label: m.t("删除", "Remove")}}
		j, err := m.u.Select(r.Name, acts, 0)
		if err != nil {
			return err
		}
		p := "/remotes/" + strconv.FormatInt(r.ID, 10)
		if j == 0 {
			pw, err := m.u.Input(m.t("密码", "Password"), InputOptions{Secret: true, Required: true})
			if err != nil {
				return err
			}
			code, err := m.u.Input(m.t("两步验证码", "2FA code"), InputOptions{Required: true})
			if err != nil {
				return err
			}
			if err := m.call(http.MethodPost, p+"/login", nil, map[string]any{"password": pw, "code": code}, nil); err != nil {
				return err
			}
			m.u.OK(m.t("已重新登录", "Signed in"))
			return m.pause()
		}
		ok, err := m.u.Confirm(fmt.Sprintf(m.t("删除服务器 %s？（只删除本机的连接，服务器上的数据不受影响）", "Remove server %s? (only the local connection)"), r.Name), false)
		if err != nil || !ok {
			return err
		}
		if err := m.call(http.MethodDelete, p, nil, nil, nil); err != nil {
			return err
		}
		m.u.OK(m.t("已删除", "Removed"))
		return m.pause()
	})
}

// AddRemote 交互式添加远程服务器（菜单与 remote add 共用）：in 里已有的字段不再询问。
func (u *UI) AddRemote(ctx context.Context, c *cliclient.Client, in api.RemoteInput) (*store.Remote, error) {
	var err error
	ask := func(v *string, label string, secret bool) error {
		if *v != "" {
			return nil
		}
		*v, err = u.Input(label, InputOptions{Required: true, Secret: secret})
		return err
	}
	if err := ask(&in.URL, u.T("服务器地址（https://…）", "Server URL (https://…)"), false); err != nil {
		return nil, err
	}
	if pu, perr := url.Parse(in.URL); perr == nil && pu.Scheme == "http" && !in.ConfirmPlainHTTP {
		u.Println(u.Red(u.T("这是明文 http 地址：只允许回环与私有网段，密码会以明文传输。", "This is a plain http address: only loopback / private networks are allowed and the password is sent unencrypted.")))
		ok, err := u.Confirm(u.T("确认继续？", "Continue?"), false)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrBack
		}
		in.ConfirmPlainHTTP = true
	}
	if in.Name == "" {
		def := ""
		if pu, perr := url.Parse(in.URL); perr == nil {
			def = strings.Split(pu.Hostname(), ".")[0]
		}
		if in.Name, err = u.Input(u.T("名称（出现在路径里）", "Name (used in paths)"), InputOptions{Default: def, Required: true}); err != nil {
			return nil, err
		}
	}
	if err := ask(&in.Username, u.T("用户名", "Username"), false); err != nil {
		return nil, err
	}
	if err := ask(&in.Password, u.T("密码", "Password"), true); err != nil {
		return nil, err
	}
	if err := ask(&in.Code, u.T("两步验证码", "2FA code"), false); err != nil {
		return nil, err
	}
	var out store.Remote
	if err := c.Call(ctx, http.MethodPost, "/remotes", nil, in, &out); err != nil {
		return nil, err
	}
	u.OK(fmt.Sprintf(u.T("已添加服务器 %s，它上面的存储出现在 /%s/ 下", "Added server %s; its storages appear under /%s/"), out.Name, out.Name))
	return &out, nil
}

// ---------- 9 后台运行 ----------

func (m *Menu) background() error {
	if m.h.Service == nil {
		return errors.New(m.t("此版本不支持开机自启", "Not supported"))
	}
	var userSt, sysSt string
	return m.loop(func() string {
		d := m.t("守护进程：未运行", "Daemon: not running")
		if m.running() {
			d = m.t("守护进程：运行中", "Daemon: running")
		}
		return d + m.t("  开机自启（用户）：", "  Autostart (user): ") + userSt + m.t("  （系统）：", "  (system): ") + sysSt
	}, func() ([]Item, error) {
		userSt, _ = m.h.Service("status", false)
		sysSt, _ = m.h.Service("status", true)
		return []Item{
			{Label: m.t("安装开机自启（当前用户，登录后启动）", "Install autostart (current user, at login)")},
			{Label: m.t("卸载开机自启（当前用户）", "Remove autostart (current user)")},
			{Label: m.t("安装为系统服务（无人登录也运行，需要 root / 管理员）", "Install as system service (needs root/admin)")},
			{Label: m.t("卸载系统服务", "Remove system service")},
			{Label: m.t("在后台启动守护进程", "Start the daemon in the background")},
			{Label: m.t("停止守护进程", "Stop the daemon")},
		}, nil
	}, func(i int) error {
		var err error
		switch i {
		case 0:
			if _, err = m.h.Service("install", false); err == nil {
				_, err = m.h.Service("start", false)
			}
		case 1:
			_, err = m.h.Service("uninstall", false)
		case 2:
			if _, err = m.h.Service("install", true); err == nil {
				_, err = m.h.Service("start", true)
			}
		case 3:
			_, err = m.h.Service("uninstall", true)
		case 4:
			err = m.h.StartDaemon()
		case 5:
			err = m.h.StopDaemon()
		}
		if err != nil {
			return err
		}
		m.u.OK(m.t("完成", "Done"))
		return m.pause()
	})
}

// ---------- 10 更新 ----------

func (m *Menu) update() error {
	var info api.UpdateInfo
	return m.loop(func() string {
		s := m.t("当前版本 ", "Current ") + info.Current
		switch {
		case info.Available:
			s += m.t("  有新版本 ", "  new version ") + info.Latest
		case info.CheckedAt != nil:
			s += m.t("  已是最新", "  up to date")
		}
		if info.Error != "" {
			s += "  " + info.Error
		}
		return s
	}, func() ([]Item, error) {
		p, err := m.c.Update(m.ctx, false)
		if err != nil {
			return nil, err
		}
		info = *p
		return []Item{{Label: m.t("立即检查", "Check now")}, {Label: m.t("立即升级", "Upgrade now"), Disabled: !info.Available}, {Label: m.t("更新说明", "Release notes"), Disabled: info.Notes == ""}}, nil
	}, func(i int) error {
		switch i {
		case 0:
			ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
			defer cancel()
			if _, err := m.c.Update(ctx, true); err != nil {
				return err
			}
			return nil
		case 1:
			ok, err := m.u.Confirm(fmt.Sprintf(m.t("升级到 %s 并重启守护进程？（挂载会先卸载，传输任务重启后继续）", "Upgrade to %s and restart the daemon?"), info.Latest), true)
			if err != nil || !ok {
				return err
			}
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Minute)
			defer cancel()
			if _, err := m.c.ApplyUpdate(ctx); err != nil {
				return err
			}
			m.u.OK(m.t("新版本已安装，守护进程正在重启。", "Installed; the daemon is restarting."))
			return m.pause()
		}
		m.u.Println(Sanitize(info.Notes))
		return m.pause()
	})
}

// ---------- 11 日志 ----------

func (m *Menu) logs() error {
	if m.h.LogTail == nil {
		return errors.New(m.t("没有日志", "No logs"))
	}
	lines, err := m.h.LogTail(60)
	if err != nil {
		return err
	}
	if len(lines) == 0 {
		m.u.Println(m.t("（还没有日志）", "(no logs yet)"))
	}
	for _, l := range lines {
		m.u.Println(Truncate(Sanitize(l), m.u.Width()*3))
	}
	m.u.Println(m.u.Dim(m.t("持续查看：lemuni-drive logs -f", "Follow: lemuni-drive logs -f")))
	return m.pause()
}
