package tui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Hooks 是菜单需要的本机操作（守护进程启停、开机自启、日志），由命令行入口提供。
type Hooks struct {
	// Exe 是本程序的绝对路径（生成 MCP 接入配置用）。
	Exe string
	// DataDir 非默认数据目录时非空（生成 MCP 接入配置用）。
	DataDir string
	// StartDaemon 在后台启动守护进程。
	StartDaemon func() error
	// StopDaemon 正常停止守护进程。
	StopDaemon func() error
	// Service 开机自启：action 为 install / uninstall / start / stop / status；status 返回状态说明。
	Service func(action string, system bool) (string, error)
	// LogTail 返回最新日志的最后 n 行。
	LogTail func(n int) ([]string, error)
}

// Menu 是交互式菜单（spec §5.1）。
type Menu struct {
	u   *UI
	c   *cliclient.Client
	h   Hooks
	ctx context.Context

	// storageDrivers 是浏览时见过的存储条目（统一路径 → 驱动 ID），driverLinks 是驱动的链接能力（menu_publiclink.go）。
	storageDrivers map[string]string
	driverLinks    map[string][]string
}

// RunMenu 运行交互式菜单，直到用户退出。
func RunMenu(ctx context.Context, u *UI, c *cliclient.Client, h Hooks) error {
	m := &Menu{u: u, c: c, h: h, ctx: ctx}
	return m.main()
}

// done 处理一次操作的结果：ErrBack 忽略，ErrInterrupt 向上传，其他错误显示出来。
func (m *Menu) done(err error) error {
	switch {
	case err == nil, errors.Is(err, ErrBack):
		return nil
	case errors.Is(err, ErrInterrupt):
		return err
	}
	m.u.Error(cliclient.Message(err))
	return nil
}

// pause 显示结果后等用户按键。
func (m *Menu) pause() error {
	if err := m.u.Pause(); errors.Is(err, ErrInterrupt) {
		return err
	}
	return nil
}

func (m *Menu) call(method, p string, q url.Values, body, out any) error {
	ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
	defer cancel()
	return m.c.Call(ctx, method, p, q, body, out)
}

// loop 反复显示一个菜单，直到用户返回；items 每次重新生成，act 处理选中项。
func (m *Menu) loop(title func() string, items func() ([]Item, error), act func(i int) error) error {
	def := 0
	for {
		list, err := items()
		if err != nil {
			if e := m.done(err); e != nil {
				return e
			}
			return m.pause()
		}
		i, err := m.u.Select(title(), list, def)
		if err != nil {
			if errors.Is(err, ErrBack) {
				return nil
			}
			return err
		}
		def = i
		if err := m.done(act(i)); err != nil {
			return err
		}
	}
}

func (m *Menu) t(zh, en string) string { return m.u.T(zh, en) }

func (m *Menu) main() error {
	u := m.u
	if !m.running() {
		u.Println(u.Yellow(m.t("守护进程没有运行。", "The daemon is not running.")))
		if m.h.StartDaemon != nil {
			ok, err := u.Confirm(m.t("现在在后台启动它？", "Start it in the background now?"), true)
			if err != nil {
				return ignoreBack(err)
			}
			if ok {
				if err := m.h.StartDaemon(); err != nil {
					u.Error(err.Error())
				} else {
					u.OK(m.t("守护进程已在后台启动。", "The daemon is running in the background."))
				}
			}
		}
	}
	type entry struct {
		zh, en string
		fn     func() error
	}
	entries := []entry{
		{"概况", "Overview", m.overview},
		{"存储", "Storages", m.storages},
		{"浏览文件", "Browse files", func() error { return m.browse("/") }},
		{"打开分享链接", "Open a share link", m.openShare},
		{"挂载", "Mounts", m.mounts},
		{"传输任务与定时任务", "Transfers and scheduled jobs", m.tasksMenu},
		{"Web 端", "Web access", m.server},
		{"MCP（AI 接入）", "MCP (AI access)", m.mcp},
		{"远程服务器", "Remote servers", m.remotes},
		{"后台运行", "Background service", m.background},
		{"检查更新", "Updates", m.update},
		{"日志", "Logs", m.logs},
	}
	for {
		items := make([]Item, 0, len(entries)+1)
		for _, e := range entries {
			items = append(items, Item{Label: m.t(e.zh, e.en)})
		}
		items = append(items, Item{Label: m.t("退出", "Quit")})
		i, err := u.Select("LemuniDrive", items, 0)
		if err != nil || i == len(entries) {
			return nil
		}
		if err := m.done(entries[i].fn()); err != nil {
			if errors.Is(err, ErrInterrupt) {
				return nil
			}
			return err
		}
	}
}

func ignoreBack(err error) error {
	if errors.Is(err, ErrBack) || errors.Is(err, ErrInterrupt) {
		return nil
	}
	return err
}

func (m *Menu) running() bool {
	ctx, cancel := context.WithTimeout(m.ctx, 3*time.Second)
	defer cancel()
	_, err := m.c.Info(ctx)
	return err == nil
}

// ---------- 1 概况 ----------

func (m *Menu) overview() error {
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
	defer cancel()
	st, err := CollectStatus(ctx, m.c)
	if err != nil {
		return err
	}
	m.u.PrintStatus(st)
	return m.pause()
}

// ---------- 2 存储 ----------

func storageHint(u *UI, s engine.StorageInfo) string {
	h := s.Driver
	switch s.Status {
	case "", "ok":
	case "auth_expired":
		h += "  " + u.T("需要重新登录", "login expired")
	default:
		h += "  " + s.Status
	}
	if s.ReadOnly {
		h += "  " + u.T("只读", "read-only")
	}
	if s.Remote != 0 {
		h += "  " + u.T("远程", "remote")
	}
	return h
}

func (m *Menu) storages() error {
	var list []engine.StorageInfo
	return m.loop(func() string { return m.t("存储", "Storages") }, func() ([]Item, error) {
		var err error
		list, err = m.c.Storages(m.ctx)
		if err != nil {
			return nil, err
		}
		items := []Item{{Label: m.t("添加存储", "Add storage")}}
		for _, s := range list {
			items = append(items, Item{Label: s.Name, Hint: storageHint(m.u, s)})
		}
		return items, nil
	}, func(i int) error {
		if i == 0 {
			return m.addStorage()
		}
		return m.storageActions(list[i-1])
	})
}

func (m *Menu) chooseDriver() (*vfs.DriverInfo, error) {
	ds, err := m.c.Drivers(m.ctx)
	if err != nil {
		return nil, err
	}
	order := map[string]int{"netdisk": 0, "object": 1, "protocol": 2, "local": 3, "lemuni": 4}
	sort.SliceStable(ds, func(i, j int) bool { return order[ds[i].Group] < order[ds[j].Group] })
	items := make([]Item, len(ds))
	for i, d := range ds {
		name := d.Name
		if m.u.lang == LangEN && d.NameEN != "" {
			name = d.NameEN
		}
		items[i] = Item{Label: name, Hint: d.ID}
	}
	i, err := m.u.Select(m.t("选择存储类型", "Choose a storage type"), items, 0)
	if err != nil {
		return nil, err
	}
	return &ds[i], nil
}

// AddStorage 交互式添加存储（菜单与 storage add 共用）：选驱动、起名、填表、需要时扫码登录、添加并测试。
// preset 为命令行给出的配置；driver 为空时让用户选。
func (u *UI) AddStorage(ctx context.Context, c *cliclient.Client, driver, name string, preset map[string]any, in engine.StorageInput, login bool) (*engine.StorageInfo, error) {
	var d *vfs.DriverInfo
	var err error
	if driver == "" {
		m := &Menu{u: u, c: c, ctx: ctx}
		if d, err = m.chooseDriver(); err != nil {
			return nil, err
		}
	} else if d, err = c.Driver(ctx, driver); err != nil {
		return nil, err
	}
	if name == "" {
		name, err = u.Input(u.T("存储名称（出现在路径里，如 oss-prod）", "Storage name (used in paths, e.g. oss-prod)"), InputOptions{Required: true,
			Validate: func(s string) error {
				if err := engine.ValidStorageName(s); err != nil {
					return errors.New(u.T("名称只能用字母、数字、汉字、_ . -，不能以点开头，最长 64 个字符", "Use letters, digits, CJK, _ . - only; no leading dot; up to 64 characters"))
				}
				return nil
			}})
		if err != nil {
			return nil, err
		}
	}
	cfg, err := u.DriverForm(d, FormOptions{Preset: preset})
	if err != nil {
		return nil, err
	}
	in.Name, in.Driver, in.Config = &name, d.ID, cfg
	if d.Auth != nil && login {
		u.Println(u.T("这个存储需要登录授权。", "This storage needs you to sign in."))
		sess, err := u.RunLogin(ctx, c, 0, d.ID, cfg)
		if err != nil {
			return nil, err
		}
		in.AuthSession = sess
	}
	info, err := c.AddStorage(ctx, in)
	if err != nil {
		return nil, err
	}
	u.OK(fmt.Sprintf(u.T("已添加存储 %s（路径 /%s）", "Added storage %s (path /%s)"), info.Name, info.Name))
	return info, nil
}

func (m *Menu) addStorage() error {
	_, err := m.u.AddStorage(m.ctx, m.c, "", "", nil, engine.StorageInput{}, true)
	if err != nil {
		return err
	}
	return m.pause()
}

func (m *Menu) storageActions(s engine.StorageInfo) error {
	u := m.u
	d, _ := m.c.Driver(m.ctx, s.Driver)
	type act struct {
		label string
		fn    func() error
	}
	acts := []act{
		{m.t("详情", "Details"), func() error {
			u.Println(fmt.Sprintf("%s: %s  %s: %s  %s: %s", m.t("名称", "Name"), s.Name, m.t("驱动", "Driver"), s.Driver, m.t("状态", "Status"), s.Status))
			if s.StatusMsg != "" {
				u.Println(Sanitize(s.StatusMsg))
			}
			keys := make([]string, 0, len(s.Config))
			for k := range s.Config {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := s.Config[k]
				if isSecretSet(v) {
					v = m.t("（已设置）", "(set)")
				}
				u.Println("  " + k + " = " + Sanitize(fmt.Sprint(v)))
			}
			return m.pause()
		}},
		{m.t("测试连接", "Test connection"), func() error {
			if err := m.c.TestStorage(m.ctx, s.ID); err != nil {
				return err
			}
			u.OK(m.t("连接正常", "Connection OK"))
			return m.pause()
		}},
		{m.t("编辑", "Edit"), func() error {
			if d == nil {
				return errors.New(m.t("找不到驱动", "driver not found"))
			}
			cfg, err := u.DriverForm(d, FormOptions{Existing: s.Config})
			if err != nil {
				return err
			}
			in := engine.StorageInput{}
			if len(cfg) > 0 {
				in.Config = cfg
			}
			ro, err := u.Confirm(m.t("只读", "Read-only"), s.ReadOnly)
			if err != nil {
				return err
			}
			hid, err := u.Confirm(m.t("对 AI 隐藏", "Hidden from AI"), s.HiddenAI)
			if err != nil {
				return err
			}
			in.ReadOnly, in.HiddenAI = &ro, &hid
			if _, err := m.c.UpdateStorage(m.ctx, s.ID, in); err != nil {
				return err
			}
			u.OK(m.t("已保存", "Saved"))
			return m.pause()
		}},
	}
	if d != nil && d.Auth != nil {
		acts = append(acts, act{m.t("重新登录", "Sign in again"), func() error {
			if _, err := u.RunLogin(m.ctx, m.c, s.ID, "", nil); err != nil {
				return err
			}
			return m.pause()
		}})
	}
	acts = append(acts, act{m.t("删除", "Remove"), func() error {
		ok, err := u.Confirm(fmt.Sprintf(m.t("删除存储 %s？（只删除连接配置，不删除存储里的文件）", "Remove storage %s? (only the connection is removed, not the files)"), s.Name), false)
		if err != nil || !ok {
			return err
		}
		if err := m.c.RemoveStorage(m.ctx, s.ID); err != nil {
			return err
		}
		u.OK(m.t("已删除", "Removed"))
		return ErrBack
	}})
	items := make([]Item, len(acts))
	for i, a := range acts {
		items[i] = Item{Label: a.label}
	}
	for {
		i, err := u.Select(s.Name, items, 0)
		if err != nil {
			return ignoreBack(err)
		}
		if err := acts[i].fn(); err != nil {
			if errors.Is(err, ErrBack) && i == len(acts)-1 {
				return nil
			}
			if e := m.done(err); e != nil {
				return e
			}
		}
	}
}

// ---------- 3 浏览文件 ----------

func joinPath(dir, name string) string {
	if dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}

func parentPath(p string) string {
	if i := strings.LastIndex(p, "/"); i > 0 {
		return p[:i]
	}
	return "/"
}

func (m *Menu) browse(dir string) error {
	u := m.u
	var list []engine.Entry
	const baseFixed = 3
	for {
		var truncated bool
		var err error
		list, truncated, err = m.c.ListAll(m.ctx, dir, 5000)
		if err != nil {
			if e := m.done(err); e != nil {
				return e
			}
			if dir == "/" {
				return m.pause()
			}
			dir = parentPath(dir)
			continue
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].IsDir != list[j].IsDir {
				return list[i].IsDir
			}
			return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
		})
		m.noteStorages(dir, list)
		items := []Item{{Label: m.t("[上传到这里]", "[Upload here]")}, {Label: m.t("[新建文件夹]", "[New folder]")}, {Label: "..", Disabled: dir == "/"}}
		fixed := baseFixed
		exportAt := -1
		if dir != "/" && m.linkCap(dir, vfs.LinkCapPublic) {
			exportAt = fixed
			items = append(items, Item{Label: m.t("[导出这个文件夹的访问链接]", "[Export access links of this folder]")})
			fixed++
		}
		for _, e := range list {
			if e.IsDir {
				h := ""
				if e.Kind != "" {
					h = e.Driver
				}
				items = append(items, Item{Label: e.Name + "/", Hint: h})
			} else {
				items = append(items, Item{Label: e.Name, Hint: Size(e.Size) + "  " + Time(e.ModTime)})
			}
		}
		title := dir
		if truncated {
			title += m.t("（只显示前 5000 项）", " (first 5000 items)")
		}
		i, err := u.Select(title, items, fixed)
		if err != nil {
			if errors.Is(err, ErrBack) {
				if dir == "/" {
					return nil
				}
				dir = parentPath(dir)
				continue
			}
			return err
		}
		switch {
		case i == 0:
			if err := m.done(m.upload(dir)); err != nil {
				return err
			}
		case i == 1:
			name, err := u.Input(m.t("文件夹名", "Folder name"), InputOptions{Required: true})
			if err == nil {
				_, err = m.c.Mkdir(m.ctx, joinPath(dir, name))
			}
			if e := m.done(err); e != nil {
				return e
			}
		case i == 2:
			dir = parentPath(dir)
		case i == exportAt:
			if err := m.done(m.exportLinks(dir)); err != nil {
				return err
			}
			if err := m.pause(); err != nil {
				return err
			}
		default:
			e := list[i-fixed]
			p := joinPath(dir, e.Name)
			if e.IsDir {
				dir = p
				continue
			}
			if err := m.done(m.fileActions(p, e)); err != nil {
				return err
			}
		}
	}
}

func (m *Menu) upload(dir string) error {
	u := m.u
	local, err := u.Input(m.t("本机文件或文件夹路径", "Local file or folder path"), InputOptions{Required: true})
	if err != nil {
		return err
	}
	local = ExpandHome(local)
	fi, err := os.Stat(local)
	if err != nil {
		return err
	}
	dst := joinPath(dir, filepath.Base(local))
	if fi.IsDir() {
		abs, _ := filepath.Abs(local)
		t, err := m.c.CreateTask(m.ctx, engine.TaskSpec{Kind: "upload", Src: abs, Dst: dst, Conflict: engine.ConflictRename})
		if err != nil {
			return err
		}
		u.OK(fmt.Sprintf(m.t("已创建上传任务 %s（在「传输任务」里查看进度）", "Upload task %s created (see Transfers)"), t.ID))
		return m.pause()
	}
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	e, err := m.c.Write(m.ctx, dst, f, cliclient.WriteOptions{Size: fi.Size(), Conflict: "rename", ModTime: fi.ModTime()})
	if err != nil {
		return err
	}
	u.OK(fmt.Sprintf(m.t("已上传到 %s", "Uploaded to %s"), joinPath(dir, e.Name)))
	return m.pause()
}

func (m *Menu) fileActions(p string, e engine.Entry) error {
	u := m.u
	items := []Item{{Label: m.t("下载到本机", "Download")}, {Label: m.t("复制路径", "Copy path")}, {Label: m.t("详情", "Details")},
		{Label: m.t("改名", "Rename")}, {Label: m.t("删除（进回收站）", "Delete (to trash)")}}
	if m.linkCap(p, vfs.LinkCapPublic) {
		items = append(items, Item{Label: m.t("生成访问链接", "Create access link")})
	}
	i, err := u.Select(p, items, 0)
	if err != nil {
		return err
	}
	switch i {
	case 5:
		if err := m.publicLink(p); err != nil {
			return err
		}
	case 0:
		def := e.Name
		if wd, err := os.Getwd(); err == nil {
			def = filepath.Join(wd, e.Name)
		}
		local, err := u.Input(m.t("保存到", "Save to"), InputOptions{Default: def})
		if err != nil {
			return err
		}
		n, err := Download(m.ctx, m.c, p, ExpandHome(local), false)
		if err != nil {
			return err
		}
		u.OK(fmt.Sprintf(m.t("已下载 %s", "Downloaded %s"), Size(n)))
	case 1:
		u.Println(p)
		if u.ansi {
			// OSC 52：支持的终端会把路径放进剪贴板
			fmt.Fprintf(u.out, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(p)))
			u.Println(u.Dim(m.t("（终端支持时已复制到剪贴板）", "(copied to clipboard if the terminal supports it)")))
		}
	case 2:
		u.Println(Table([][]string{
			{m.t("路径", "Path"), p},
			{m.t("大小", "Size"), fmt.Sprintf("%s (%d)", Size(e.Size), e.Size)},
			{m.t("修改时间", "Modified"), Time(e.ModTime)},
			{"MIME", e.MIME},
			{m.t("哈希", "Hashes"), fmt.Sprint(e.Hashes)},
		}, u.Width()))
	case 3:
		name, err := u.Input(m.t("新名字", "New name"), InputOptions{Default: e.Name, Required: true})
		if err != nil {
			return err
		}
		if _, err := m.c.Rename(m.ctx, p, name); err != nil {
			return err
		}
		u.OK(m.t("已改名", "Renamed"))
	case 4:
		ok, err := u.Confirm(fmt.Sprintf(m.t("删除 %s？", "Delete %s?"), p), false)
		if err != nil || !ok {
			return err
		}
		if err := m.c.Delete(m.ctx, p, false); err != nil {
			return err
		}
		u.OK(m.t("已移到回收站", "Moved to trash"))
	}
	return m.pause()
}

// ExpandHome 把开头的 ~ 换成用户主目录。
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}

// Download 把统一路径 p 的文件流式下载到本机 local（先写 .lemuni-part 临时文件，完成后改名）。
// local 是已存在的目录时下载到目录里。overwrite 为假时目标已存在则报错。返回字节数。
func Download(ctx context.Context, c *cliclient.Client, p, local string, overwrite bool) (int64, error) {
	if fi, err := os.Stat(local); err == nil && fi.IsDir() {
		local = filepath.Join(local, pathBase(p))
	}
	if _, err := os.Lstat(local); err == nil && !overwrite {
		return 0, fmt.Errorf("本机文件 %s 已存在（加 --force 覆盖）", local)
	}
	rc, _, err := c.Read(ctx, p, 0, 0)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	tmp, err := os.CreateTemp(filepath.Dir(local), "."+filepath.Base(local)+".*.lemuni-part")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(tmp, rc)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), local)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return n, err
	}
	return n, nil
}

func pathBase(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// queryLimit 构造 limit 查询参数。
func queryLimit(n int) url.Values { return url.Values{"limit": {strconv.Itoa(n)}} }

var _ = http.MethodGet
