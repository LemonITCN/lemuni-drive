package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// ---------- 4 挂载 ----------

func (m *Menu) mounts() error {
	var list []cliclient.Mount
	return m.loop(func() string { return m.t("挂载", "Mounts") }, func() ([]Item, error) {
		var err error
		if list, err = m.c.Mounts(m.ctx); err != nil {
			return nil, err
		}
		items := []Item{{Label: m.t("新建挂载", "New mount")}}
		for _, x := range list {
			h := x.Source + "  " + x.State
			if x.PendingUploads > 0 {
				h += fmt.Sprintf(m.t("  待上传 %d", "  %d pending"), x.PendingUploads)
			}
			items = append(items, Item{Label: x.Mountpoint, Hint: h})
		}
		return items, nil
	}, func(i int) error {
		if i == 0 {
			return m.newMount()
		}
		return m.mountActions(list[i-1])
	})
}

// DefaultMountPoint 返回挂载点建议：Windows 用空（由守护进程选盘符），其他系统 ~/LemuniDrive/<名字>。
func DefaultMountPoint(name string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if name == "" || name == "/" {
		name = "LemuniDrive"
	}
	return filepath.Join(h, "LemuniDrive", name)
}

func (m *Menu) newMount() error {
	u := m.u
	src, err := u.Input(m.t("要挂载的路径（如 /oss-prod 或 / 表示全部）", "Path to mount (e.g. /oss-prod, or / for everything)"), InputOptions{Default: "/", Required: true})
	if err != nil {
		return err
	}
	mp, err := u.Input(m.t("挂载点（本机目录；Windows 可填盘符如 X:，留空自动选择）", "Mount point (local folder; X: on Windows; empty = automatic)"),
		InputOptions{Default: DefaultMountPoint(pathBase(src))})
	if err != nil {
		return err
	}
	modes := []Item{{Label: m.t("完整缓存（推荐）", "Full cache (recommended)"), Hint: "full"}, {Label: m.t("只缓存写入", "Cache writes only"), Hint: "writes"}, {Label: m.t("不缓存", "No cache"), Hint: "off"}}
	mi, err := u.Select(m.t("缓存方式", "Cache mode"), modes, 0)
	if err != nil {
		return err
	}
	ro, err := u.Confirm(m.t("只读挂载？", "Mount read-only?"), false)
	if err != nil {
		return err
	}
	var out cliclient.Mount
	body := map[string]any{"source": src, "mountpoint": ExpandHome(mp), "cache_mode": modes[mi].Hint, "read_only": ro}
	if err := m.call(http.MethodPost, "/mounts", nil, body, &out); err != nil {
		return err
	}
	u.OK(fmt.Sprintf(m.t("已挂载到 %s", "Mounted at %s"), out.Mountpoint))
	return m.pause()
}

func (m *Menu) mountActions(x cliclient.Mount) error {
	u := m.u
	id := "/mounts/" + strconv.FormatInt(x.ID, 10)
	items := []Item{{Label: m.t("详情", "Details")}, {Label: m.t("释放缓存", "Free cache")}, {Label: m.t("重试失败的上传", "Retry failed uploads")}, {Label: m.t("卸载", "Unmount")}}
	i, err := u.Select(x.Mountpoint, items, 0)
	if err != nil {
		return err
	}
	switch i {
	case 0:
		rows := [][]string{{m.t("挂载点", "Mount point"), x.Mountpoint}, {m.t("来源", "Source"), x.Source}, {m.t("状态", "State"), x.State},
			{m.t("方式", "Backend"), x.Backend}, {m.t("缓存", "Cache"), x.CacheMode + "  " + Size(x.CacheUsed)},
			{m.t("待上传 / 失败", "Pending / failed"), fmt.Sprintf("%d / %d", x.PendingUploads, x.FailedUploads)}}
		if x.Error != "" {
			rows = append(rows, []string{m.t("错误", "Error"), x.Error})
		}
		if x.WebDAV != nil {
			rows = append(rows, []string{"WebDAV", x.WebDAV.URL}, []string{m.t("用户名", "Username"), x.WebDAV.Username}, []string{m.t("密码", "Password"), x.WebDAV.Password})
		}
		u.Printf("%s", Table(rows, u.Width()))
	case 1:
		if err := m.call(http.MethodPost, id+"/free", nil, map[string]any{"path": "/"}, nil); err != nil {
			return err
		}
		u.OK(m.t("已释放缓存（未上传的文件会保留）", "Cache freed (files not yet uploaded are kept)"))
	case 2:
		if err := m.call(http.MethodPost, id+"/retry", nil, map[string]any{}, nil); err != nil {
			return err
		}
		u.OK(m.t("已重新排队上传", "Uploads queued again"))
	case 3:
		ok, err := u.Confirm(fmt.Sprintf(m.t("卸载 %s？", "Unmount %s?"), x.Mountpoint), true)
		if err != nil || !ok {
			return err
		}
		if err := m.call(http.MethodDelete, id, nil, nil, nil); err != nil {
			return err
		}
		u.OK(m.t("已卸载", "Unmounted"))
	}
	return m.pause()
}

// ---------- 5 传输任务与定时任务 ----------

func (m *Menu) tasksMenu() error {
	items := []Item{{Label: m.t("传输任务", "Transfers")}, {Label: m.t("定时任务", "Scheduled jobs")}, {Label: m.t("新建定时任务", "New scheduled job")}}
	return m.loop(func() string { return m.t("传输任务与定时任务", "Transfers and scheduled jobs") }, func() ([]Item, error) { return items, nil }, func(i int) error {
		switch i {
		case 0:
			return m.tasks()
		case 1:
			return m.jobs()
		}
		return m.newJob()
	})
}

// TaskLine 是任务的一行说明。
func TaskLine(t *engine.Task) string {
	prog := ""
	if t.BytesTotal > 0 {
		prog = fmt.Sprintf(" %d%%", t.BytesDone*100/t.BytesTotal)
	}
	return fmt.Sprintf("%s %s → %s  %s%s  %d/%d", t.Spec.Kind, t.Spec.Src, t.Spec.Dst, t.State, prog, t.FilesDone, t.FilesTotal)
}

func (m *Menu) tasks() error {
	var list []engine.Task
	return m.loop(func() string { return m.t("传输任务（最近 100 个）", "Transfers (latest 100)") }, func() ([]Item, error) {
		var pg cliclient.Page[engine.Task]
		if err := m.call(http.MethodGet, "/tasks", queryLimit(100), nil, &pg); err != nil {
			return nil, err
		}
		list = pg.Items
		if len(list) == 0 {
			return []Item{{Label: m.t("（没有任务）", "(no tasks)"), Disabled: true}}, nil
		}
		items := make([]Item, len(list))
		for i := range list {
			items[i] = Item{Label: list[i].ID, Hint: TaskLine(&list[i])}
		}
		return items, nil
	}, func(i int) error {
		t := list[i]
		u := m.u
		acts := []Item{{Label: m.t("详情", "Details")}, {Label: m.t("取消", "Cancel"), Disabled: cliclient.TaskFinished(&t)},
			{Label: m.t("重试", "Retry"), Disabled: t.State != "failed" && t.State != "canceled"}}
		j, err := u.Select(t.ID, acts, 0)
		if err != nil {
			return err
		}
		p := "/tasks/" + url.PathEscape(t.ID)
		switch j {
		case 0:
			u.Println(TaskLine(&t))
			if t.Error != "" {
				u.Println(u.Red(Sanitize(t.Error)))
			}
			for _, f := range t.Failures {
				u.Println("  " + Sanitize(f.Path) + ": " + Sanitize(f.Error))
			}
		case 1:
			if err := m.call(http.MethodPost, p+"/cancel", nil, map[string]any{}, nil); err != nil {
				return err
			}
			u.OK(m.t("已取消", "Canceled"))
		case 2:
			if err := m.call(http.MethodPost, p+"/retry", nil, map[string]any{}, nil); err != nil {
				return err
			}
			u.OK(m.t("已重新开始", "Restarted"))
		}
		return m.pause()
	})
}

// JobView 是定时任务（接口的扁平字段）。
type JobView struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Src       string     `json:"src"`
	Dst       string     `json:"dst"`
	Schedule  string     `json:"schedule"`
	Enabled   bool       `json:"enabled"`
	LastRun   *time.Time `json:"last_run,omitempty"`
	NextRun   *time.Time `json:"next_run,omitempty"`
	LastState string     `json:"last_state,omitempty"`
	Running   bool       `json:"running"`
}

func (m *Menu) jobs() error {
	var list []JobView
	return m.loop(func() string { return m.t("定时任务", "Scheduled jobs") }, func() ([]Item, error) {
		var pg cliclient.Page[JobView]
		if err := m.call(http.MethodGet, "/jobs", nil, nil, &pg); err != nil {
			return nil, err
		}
		list = pg.Items
		if len(list) == 0 {
			return []Item{{Label: m.t("（没有定时任务）", "(no jobs)"), Disabled: true}}, nil
		}
		items := make([]Item, len(list))
		for i, j := range list {
			h := j.Kind + "  " + j.Schedule
			if !j.Enabled {
				h += "  " + m.t("已停用", "disabled")
			}
			if j.LastState != "" {
				h += "  " + j.LastState
			}
			items[i] = Item{Label: j.Name, Hint: h}
		}
		return items, nil
	}, func(i int) error {
		j := list[i]
		u := m.u
		toggle := m.t("停用", "Disable")
		if !j.Enabled {
			toggle = m.t("启用", "Enable")
		}
		acts := []Item{{Label: m.t("立即运行", "Run now")}, {Label: m.t("运行记录", "Run history")}, {Label: toggle}, {Label: m.t("删除", "Delete")}}
		k, err := u.Select(j.Name, acts, 0)
		if err != nil {
			return err
		}
		p := "/jobs/" + strconv.FormatInt(j.ID, 10)
		switch k {
		case 0:
			if err := m.call(http.MethodPost, p+"/run", nil, map[string]any{}, nil); err != nil {
				return err
			}
			u.OK(m.t("已开始运行", "Started"))
		case 1:
			var pg cliclient.Page[store.JobRun]
			if err := m.call(http.MethodGet, p+"/runs", queryLimit(20), nil, &pg); err != nil {
				return err
			}
			rows := [][]string{{m.t("开始", "Started"), m.t("状态", "State"), m.t("文件", "Files"), m.t("大小", "Bytes"), m.t("失败", "Failed")}}
			for _, r := range pg.Items {
				rows = append(rows, []string{Time(r.Started), r.State, strconv.FormatInt(r.Files, 10), Size(r.Bytes), strconv.FormatInt(r.FilesFailed, 10)})
			}
			u.Printf("%s", Table(rows, u.Width()))
		case 2:
			en := !j.Enabled
			if err := m.call(http.MethodPatch, p, nil, map[string]any{"enabled": en}, nil); err != nil {
				return err
			}
			u.OK(m.t("已保存", "Saved"))
		case 3:
			ok, err := u.Confirm(fmt.Sprintf(m.t("删除定时任务 %s？", "Delete job %s?"), j.Name), false)
			if err != nil || !ok {
				return err
			}
			if err := m.call(http.MethodDelete, p, nil, nil, nil); err != nil {
				return err
			}
			u.OK(m.t("已删除", "Deleted"))
		}
		return m.pause()
	})
}

func (m *Menu) newJob() error {
	u := m.u
	kinds := []Item{{Label: m.t("复制（已存在且相同的跳过）", "Copy (skip identical)"), Hint: "copy"}, {Label: m.t("单向同步（目标多出的进回收站）", "One-way sync"), Hint: "sync"},
		{Label: m.t("备份（按时间戳归档）", "Backup (timestamped)"), Hint: "backup"}, {Label: m.t("上传本机目录", "Upload a local folder"), Hint: "upload"}}
	k, err := u.Select(m.t("类型", "Kind"), kinds, 0)
	if err != nil {
		return err
	}
	kind := kinds[k].Hint
	name, err := u.Input(m.t("名称", "Name"), InputOptions{Required: true})
	if err != nil {
		return err
	}
	srcLabel := m.t("源路径（统一路径，如 /oss-prod/data）", "Source (unified path, e.g. /oss-prod/data)")
	if kind == "upload" {
		srcLabel = m.t("本机目录（绝对路径）", "Local folder (absolute path)")
	}
	src, err := u.Input(srcLabel, InputOptions{Required: true})
	if err != nil {
		return err
	}
	if kind == "upload" {
		src, _ = filepath.Abs(ExpandHome(src))
	}
	dst, err := u.Input(m.t("目标路径", "Destination"), InputOptions{Required: true})
	if err != nil {
		return err
	}
	cron, err := u.Input(m.t("计划（5 段 cron，如 0 2 * * * 表示每天 02:00；或 @every 6h）", "Schedule (5-field cron like 0 2 * * *, or @every 6h)"), InputOptions{Default: "0 2 * * *", Required: true})
	if err != nil {
		return err
	}
	body := map[string]any{"name": name, "kind": kind, "spec": map[string]any{"src": src, "dst": dst}, "schedule": cron}
	var out JobView
	if err := m.call(http.MethodPost, "/jobs", nil, body, &out); err != nil {
		return err
	}
	u.OK(fmt.Sprintf(m.t("已创建定时任务 %s", "Created job %s"), out.Name))
	return m.pause()
}

// ---------- 6 Web 端 ----------

func (m *Menu) server() error {
	var st api.ServerStatus
	return m.loop(func() string {
		s := m.t("Web 端：关闭", "Web access: off")
		if st.Running {
			s = m.t("Web 端：开启  ", "Web access: on  ") + st.Listen
		}
		if st.Error != "" {
			s += "  " + st.Error
		}
		return s
	}, func() ([]Item, error) {
		p, err := m.c.Server(m.ctx)
		if err != nil {
			return nil, err
		}
		st = *p
		toggle := m.t("打开 Web 端", "Turn on")
		if st.Enabled {
			toggle = m.t("关闭 Web 端", "Turn off")
		}
		plain := m.t("关", "off")
		if st.AllowPlainHTTP {
			plain = m.t("开（不安全）", "on (insecure)")
		}
		return []Item{
			{Label: toggle},
			{Label: m.t("监听地址", "Listen address"), Hint: st.Listen},
			{Label: m.t("反向代理与对外地址", "Reverse proxy and public URL"), Hint: strings.Join(st.TrustedProxies, ",") + " " + st.PublicURL},
			{Label: m.t("明文 HTTP", "Plain HTTP"), Hint: plain},
			{Label: m.t("账号管理", "Accounts"), Disabled: st.NeedsSetup},
			{Label: m.t("登录设备", "Signed-in devices"), Disabled: st.NeedsSetup},
			{Label: m.t("审计日志", "Audit log")},
			{Label: m.t("反向代理配置示例", "Reverse proxy examples")},
		}, nil
	}, func(i int) error {
		switch i {
		case 0:
			return m.toggleServer(&st)
		case 1:
			v, err := m.u.Input(m.t("监听地址（如 127.0.0.1:7800；非回环地址需要反向代理或明文 HTTP 开关）", "Listen address (e.g. 127.0.0.1:7800)"), InputOptions{Default: st.Listen, Required: true})
			if err != nil {
				return err
			}
			return m.patchServer(api.ServerPatch{Listen: &v})
		case 2:
			tp, err := m.u.Input(m.t("受信任的反向代理 IP / 网段（逗号分隔，留空表示没有）", "Trusted proxy IPs/CIDRs (comma separated)"), InputOptions{Default: strings.Join(st.TrustedProxies, ",")})
			if err != nil {
				return err
			}
			pu, err := m.u.Input(m.t("对外地址（https://…，可留空）", "Public URL (https://…, optional)"), InputOptions{Default: st.PublicURL})
			if err != nil {
				return err
			}
			list := splitList(tp)
			return m.patchServer(api.ServerPatch{TrustedProxies: &list, PublicURL: &pu})
		case 3:
			m.u.Println(m.u.Red(m.t("明文 HTTP 会让密码、会话在网络上以明文传输，只应在可信局域网里使用；公网请用 HTTPS 反向代理。",
				"Plain HTTP sends passwords and sessions unencrypted; use it only on a trusted LAN, and use an HTTPS reverse proxy on the internet.")))
			on, err := m.u.Confirm(m.t("允许明文 HTTP？", "Allow plain HTTP?"), st.AllowPlainHTTP)
			if err != nil {
				return err
			}
			po, err := m.u.Confirm(m.t("明文时只接受私有网段来源？（强烈建议）", "Accept only private-network clients over plain HTTP? (recommended)"), st.PrivateOnly || !st.AllowPlainHTTP)
			if err != nil {
				return err
			}
			return m.patchServer(api.ServerPatch{AllowPlainHTTP: &on, PrivateOnly: &po})
		case 4:
			return m.users()
		case 5:
			return m.devices()
		case 6:
			return m.audit()
		}
		m.u.Println(ProxyExamples(st.Listen))
		return m.pause()
	})
}

func splitList(s string) []string {
	out := []string{}
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func (m *Menu) patchServer(p api.ServerPatch) error {
	st, err := m.c.PatchServer(m.ctx, p)
	if err != nil {
		return err
	}
	if st.Error != "" {
		m.u.Println(m.u.Yellow(Sanitize(st.Error)))
	} else {
		m.u.OK(m.t("已保存", "Saved"))
	}
	return m.pause()
}

func (m *Menu) toggleServer(st *api.ServerStatus) error {
	if st.Enabled {
		ok, err := m.u.Confirm(m.t("关闭 Web 端？（立即断开所有网络连接）", "Turn off Web access? (drops all network connections)"), true)
		if err != nil || !ok {
			return err
		}
		off := false
		return m.patchServer(api.ServerPatch{Enabled: &off})
	}
	return ServerOn(m.ctx, m.u, m.c)
}

// ProxyExamples 返回 Caddy / Nginx 的反向代理示例（spec §10.2）。
func ProxyExamples(listen string) string {
	if listen == "" {
		listen = "127.0.0.1:7800"
	}
	return `# Caddy（自动 HTTPS）
drive.example.com {
	reverse_proxy ` + listen + ` {
		flush_interval -1
	}
	request_body {
		max_size 64GB
	}
}

# Nginx
server {
	listen 443 ssl http2;
	server_name drive.example.com;
	# ssl_certificate / ssl_certificate_key …
	client_max_body_size 0;
	proxy_request_buffering off;
	location / {
		proxy_pass http://` + listen + `;
		proxy_http_version 1.1;
		proxy_set_header Host $host;
		proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
		proxy_set_header X-Forwarded-Proto $scheme;
		proxy_set_header X-Forwarded-Host $host;
		proxy_buffering off;
		proxy_read_timeout 3600s;
		proxy_send_timeout 3600s;
	}
}

# 配好后：lemuni-drive server on --trusted-proxies 127.0.0.1 --public-url https://drive.example.com
`
}

func (m *Menu) users() error {
	var list []cliclient.UserView
	return m.loop(func() string { return m.t("账号管理", "Accounts") }, func() ([]Item, error) {
		var err error
		if list, err = m.c.Users(m.ctx); err != nil {
			return nil, err
		}
		items := []Item{{Label: m.t("新建账号", "New account")}}
		for _, x := range list {
			h := ""
			if x.IsAdmin {
				h += m.t("管理员 ", "admin ")
			}
			if x.Disabled {
				h += m.t("已停用 ", "disabled ")
			}
			if x.Locked {
				h += m.t("已锁定 ", "locked ")
			}
			if !x.TOTPEnabled {
				h += m.t("未绑定两步验证", "no 2FA")
			}
			items = append(items, Item{Label: x.Username, Hint: h})
		}
		return items, nil
	}, func(i int) error {
		if i == 0 {
			return m.newUser()
		}
		return m.userActions(list[i-1])
	})
}

func (m *Menu) askPassword() (string, error) {
	for {
		p1, err := m.u.Input(m.t("密码（至少 10 位）", "Password (10+ characters)"), InputOptions{Secret: true, Required: true})
		if err != nil {
			return "", err
		}
		p2, err := m.u.Input(m.t("再输入一次", "Repeat"), InputOptions{Secret: true, Required: true})
		if err != nil {
			return "", err
		}
		if p1 == p2 {
			return p1, nil
		}
		m.u.Println(m.u.Yellow(m.t("两次输入不一致。", "Passwords do not match.")))
	}
}

func (m *Menu) newUser() error {
	name, err := m.u.Input(m.t("用户名", "Username"), InputOptions{Required: true})
	if err != nil {
		return err
	}
	pw, err := m.askPassword()
	if err != nil {
		return err
	}
	admin, err := m.u.Confirm(m.t("设为管理员？", "Make admin?"), false)
	if err != nil {
		return err
	}
	if err := m.call(http.MethodPost, "/admin/users", nil, map[string]any{"username": name, "password": pw, "is_admin": admin, "must_change_password": true}, nil); err != nil {
		return err
	}
	m.u.OK(m.t("已创建；首次登录时要求修改密码并绑定两步验证。存储授权在「授权」里设置。", "Created; the user must change the password and bind 2FA at first login. Grant storages under Grants."))
	return m.pause()
}

func (m *Menu) userActions(x cliclient.UserView) error {
	u := m.u
	p := "/admin/users/" + strconv.FormatInt(x.ID, 10)
	dis := m.t("停用", "Disable")
	if x.Disabled {
		dis = m.t("启用", "Enable")
	}
	items := []Item{{Label: m.t("授权（可用的存储与权限）", "Grants")}, {Label: m.t("重置密码", "Reset password")}, {Label: m.t("重置两步验证", "Reset 2FA")},
		{Label: m.t("解锁", "Unlock"), Disabled: !x.Locked}, {Label: dis}, {Label: m.t("删除", "Delete")}}
	i, err := u.Select(x.Username, items, 0)
	if err != nil {
		return err
	}
	switch i {
	case 0:
		return m.grants(p, x.Username)
	case 1:
		pw, err := m.askPassword()
		if err != nil {
			return err
		}
		err = m.call(http.MethodPost, p+"/reset-password", nil, map[string]any{"password": pw, "must_change_password": true}, nil)
		if err != nil {
			return err
		}
	case 2:
		if err := m.call(http.MethodPost, p+"/reset-totp", nil, map[string]any{}, nil); err != nil {
			return err
		}
	case 3:
		if err := m.call(http.MethodPost, p+"/unlock", nil, map[string]any{}, nil); err != nil {
			return err
		}
	case 4:
		if err := m.call(http.MethodPatch, p, nil, map[string]any{"disabled": !x.Disabled}, nil); err != nil {
			return err
		}
	case 5:
		ok, err := u.Confirm(fmt.Sprintf(m.t("删除账号 %s？", "Delete account %s?"), x.Username), false)
		if err != nil || !ok {
			return err
		}
		if err := m.call(http.MethodDelete, p, nil, nil, nil); err != nil {
			return err
		}
	}
	u.OK(m.t("完成", "Done"))
	return m.pause()
}

type grant struct {
	Path string `json:"path"`
	Perm string `json:"perm"`
}

func (m *Menu) grants(p, name string) error {
	u := m.u
	for {
		var g struct {
			Items []grant `json:"items"`
		}
		if err := m.call(http.MethodGet, p+"/grants", nil, nil, &g); err != nil {
			return err
		}
		items := []Item{{Label: m.t("添加授权", "Add grant")}}
		for _, x := range g.Items {
			items = append(items, Item{Label: x.Path, Hint: x.Perm})
		}
		i, err := u.Select(fmt.Sprintf(m.t("%s 的授权（选中一条删除）", "Grants of %s (select to remove)"), name), items, 0)
		if err != nil {
			return ignoreBack(err)
		}
		if i == 0 {
			path, err := u.Input(m.t("路径（/ 表示全部存储，或 /存储名/子目录）", "Path (/ for all, or /storage/sub)"), InputOptions{Required: true})
			if err != nil {
				return err
			}
			perm, err := m.choosePerm()
			if err != nil {
				return err
			}
			g.Items = append(g.Items, grant{Path: path, Perm: perm})
		} else {
			ok, err := u.Confirm(fmt.Sprintf(m.t("删除授权 %s？", "Remove grant %s?"), g.Items[i-1].Path), true)
			if err != nil || !ok {
				continue
			}
			g.Items = append(g.Items[:i-1], g.Items[i:]...)
		}
		if g.Items == nil {
			g.Items = []grant{}
		}
		if err := m.call(http.MethodPut, p+"/grants", nil, g, nil); err != nil {
			if e := m.done(err); e != nil {
				return e
			}
		}
	}
}

func (m *Menu) choosePerm() (string, error) {
	perms := []Item{{Label: m.t("只读", "Read"), Hint: "read"}, {Label: m.t("读写", "Read/write"), Hint: "write"}, {Label: m.t("读写删", "Read/write/delete"), Hint: "delete"},
		{Label: m.t("管理（含改存储配置）", "Manage"), Hint: "manage"}}
	i, err := m.u.Select(m.t("权限", "Permission"), perms, 0)
	if err != nil {
		return "", err
	}
	return perms[i].Hint, nil
}

func (m *Menu) devices() error {
	list, err := m.c.Users(m.ctx)
	if err != nil {
		return err
	}
	rows := [][]string{{m.t("账号", "Account"), m.t("最近登录", "Last login"), "IP"}}
	for _, x := range list {
		rows = append(rows, []string{x.Username, Time(x.LastLoginAt), x.LastLoginIP})
	}
	m.u.Printf("%s", Table(rows, m.u.Width()))
	m.u.Println(m.u.Dim(m.t("各账号的登录设备在网页「我的 > 登录设备」里查看和注销；重置密码会注销该账号全部会话与设备。",
		"Each account manages its devices on the web (Me > Devices); resetting the password signs out all its sessions and devices.")))
	return m.pause()
}

type auditRow struct {
	Time     time.Time `json:"time"`
	Username string    `json:"username,omitempty"`
	Source   string    `json:"source"`
	Action   string    `json:"action"`
	Path     string    `json:"path,omitempty"`
	Result   string    `json:"result"`
	IP       string    `json:"ip,omitempty"`
}

func (m *Menu) audit() error {
	var pg cliclient.Page[auditRow]
	if err := m.call(http.MethodGet, "/admin/audit", queryLimit(30), nil, &pg); err != nil {
		return err
	}
	rows := [][]string{{m.t("时间", "Time"), m.t("账号", "User"), m.t("来源", "Source"), m.t("操作", "Action"), m.t("结果", "Result"), m.t("路径", "Path")}}
	for _, r := range pg.Items {
		rows = append(rows, []string{Time(r.Time), r.Username, r.Source, r.Action, r.Result, r.Path})
	}
	m.u.Printf("%s", Table(rows, m.u.Width()))
	return m.pause()
}

// ServerOn 打开 Web 端（spec §10.3）：还没有管理员时先初始化（建管理员 + 绑定两步验证）。
func ServerOn(ctx context.Context, u *UI, c *cliclient.Client) error {
	st, err := c.Server(ctx)
	if err != nil {
		return err
	}
	if st.NeedsSetup {
		if err := u.ServerSetup(ctx, c); err != nil {
			return err
		}
	}
	on := true
	st, err = c.PatchServer(ctx, api.ServerPatch{Enabled: &on})
	if err != nil {
		return err
	}
	if st.Error != "" {
		return errors.New(st.Error)
	}
	u.OK(fmt.Sprintf(u.T("Web 端已打开：http://%s", "Web access is on: http://%s"), st.Listen))
	if st.PublicURL != "" {
		u.Println(u.T("对外地址：", "Public URL: ") + st.PublicURL)
	}
	if st.AllowPlainHTTP {
		u.Println(u.Red(u.T("警告：已允许明文 HTTP。", "Warning: plain HTTP is allowed.")))
	}
	return nil
}
