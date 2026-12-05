package tui

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
)

// 交互菜单「打开分享链接」（spec §8.4）：粘贴链接 → 看内容 → 选择 → 选目标 → 转存。

// ShareText 把浏览结果画成树状列表（命令行 share inspect 与菜单共用）。lang 为 LangEN 时用英文。
func ShareText(res *sharelink.InspectResult, lang Lang) string {
	t := func(zh, en string) string {
		if lang == LangEN {
			return en
		}
		return zh
	}
	var b strings.Builder
	title := Sanitize(res.Info.Title)
	if title == "" {
		title = t("（无标题）", "(untitled)")
	}
	fmt.Fprintf(&b, "%s  %s\n", Sanitize(res.ProviderName), title)
	var meta []string
	if res.Info.Owner != "" {
		meta = append(meta, t("分享者 ", "Shared by ")+Sanitize(res.Info.Owner))
	}
	if res.Info.Expires != nil {
		meta = append(meta, t("有效期至 ", "Expires ")+res.Info.Expires.Local().Format("2006-01-02 15:04"))
	}
	if res.Info.FileCount >= 0 {
		meta = append(meta, fmt.Sprintf(t("共 %d 个文件", "%d files"), res.Info.FileCount))
	}
	if res.Info.TotalSize >= 0 {
		meta = append(meta, Size(res.Info.TotalSize))
	}
	meta = append(meta, t("打开身份 ", "Opened via ")+Sanitize(res.OpenedVia))
	fmt.Fprintf(&b, "%s\n%s\n\n", Sanitize(res.Link), strings.Join(meta, " · "))

	base := strings.TrimRight(res.Path, "/")
	type row struct {
		path, name string
		dir        bool
		size       int64
	}
	rows := make([]row, 0, len(res.Entries))
	for _, e := range res.Entries {
		rows = append(rows, row{e.Path, e.Name, e.IsDir, e.Size})
	}
	sort.SliceStable(rows, func(i, j int) bool { return lessSharePath(rows[i].path, rows[j].path) })
	printed := map[string]bool{}
	for _, e := range rows {
		rel := strings.Trim(strings.TrimPrefix(e.path, base), "/")
		segs := strings.Split(rel, "/")
		for i := 0; i < len(segs)-1; i++ {
			anc := strings.Join(segs[:i+1], "/")
			if !printed[anc] {
				printed[anc] = true
				fmt.Fprintln(&b, strings.Repeat("  ", i)+Sanitize(segs[i])+"/")
			}
		}
		n := Sanitize(e.name)
		if e.dir {
			if printed[rel] {
				continue
			}
			printed[rel] = true
			n += "/"
		} else {
			n += "  " + Size(e.size)
		}
		fmt.Fprintln(&b, strings.Repeat("  ", len(segs)-1)+n)
	}
	if len(rows) == 0 {
		b.WriteString(t("（空）\n", "(empty)\n"))
	}
	fmt.Fprintf(&b, t("\n本次列出 %d 个文件、%d 个目录，%s", "\nListed %d files and %d folders, %s"), res.Stats.Files, res.Stats.Dirs, Size(res.Stats.Size))
	if res.Truncated {
		fmt.Fprintf(&b, t("；还有更多，续读：--cursor %s", "; more available, continue with --cursor %s"), res.NextCursor)
	}
	b.WriteString("\n")
	if len(res.CanSaveTo) > 0 {
		fmt.Fprintf(&b, t("可直接转存到：%s\n", "Can save directly to: %s\n"), strings.Join(res.CanSaveTo, t("、", ", ")))
	} else {
		b.WriteString(t("没有可直接转存的同网盘存储；转存到其他存储时需要一个可写的同网盘存储做中转\n",
			"No same-netdisk storage to save to directly; saving elsewhere needs a writable storage of this netdisk for staging\n"))
	}
	return b.String()
}

// lessSharePath 逐段比较路径，保证目录紧跟在其子项之前。
func lessSharePath(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

// openShare 是菜单「打开分享链接」。
func (m *Menu) openShare() error {
	u := m.u
	text, err := u.Input(m.t("粘贴分享链接或整段分享文字", "Paste the share link or the whole share message"), InputOptions{Required: true})
	if err != nil {
		return err
	}
	links := sharelink.Parse(text)
	if len(links) == 0 {
		return fmt.Errorf("%s", m.t("没有识别出网盘分享链接", "No netdisk share link found"))
	}
	idx := 0
	if len(links) > 1 {
		items := make([]Item, len(links))
		for i, l := range links {
			hint := Sanitize(l.ProviderName)
			if !l.Supported {
				hint += m.t("（暂不支持）", " (not supported yet)")
			}
			items[i] = Item{Label: Sanitize(l.URL), Hint: hint, Disabled: !l.Supported}
		}
		if idx, err = u.Select(m.t("文字里有多个链接，选一个", "Several links found, pick one"), items, 0); err != nil {
			return err
		}
	} else if !links[0].Supported {
		return fmt.Errorf(m.t("暂不支持%s的分享链接", "%s share links are not supported yet"), links[0].ProviderName)
	}
	req := sharelink.InspectRequest{Text: text, Index: &idx, Depth: 1}
	var res sharelink.InspectResult
	for {
		err := m.call(http.MethodPost, "/shares/inspect", nil, req, &res)
		if err == nil {
			break
		}
		if !cliclient.IsCode(err, "share_password_required") {
			return err
		}
		u.Println(u.Yellow(Sanitize(cliclient.Message(err))))
		pwd, perr := u.Input(m.t("提取码", "Extraction code"), InputOptions{Required: true})
		if perr != nil {
			return perr
		}
		req.Password = strings.TrimSpace(pwd)
	}
	for {
		u.Println("")
		u.Printf("%s", ShareText(&res, u.Lang()))
		acts := []Item{
			{Label: m.t("转存全部", "Save everything")},
			{Label: m.t("选一项转存", "Save one entry"), Disabled: len(res.Entries) == 0},
			{Label: m.t("按通配转存（例如 **/*.mp4）", "Save by pattern (e.g. **/*.mp4)")},
			{Label: m.t("展开更多层", "Expand more levels")},
		}
		if res.Truncated {
			acts = append(acts, Item{Label: m.t("继续列出", "List more")})
		}
		j, err := u.Select(m.t("要做什么", "What next"), acts, 0)
		if err != nil {
			return err
		}
		save := sharelink.SaveRequest{Text: text, Password: req.Password, Index: &idx}
		switch j {
		case 0:
			save.All = true
		case 1:
			items := make([]Item, len(res.Entries))
			for i, e := range res.Entries {
				hint := Size(e.Size)
				if e.IsDir {
					hint = m.t("目录", "folder")
				}
				items[i] = Item{Label: Sanitize(e.Path), Hint: hint}
			}
			k, err := u.Select(m.t("选择要转存的条目", "Pick the entry to save"), items, 0)
			if err != nil {
				if errors.Is(err, ErrBack) {
					continue
				}
				return err
			}
			save.Paths = []string{res.Entries[k].Path}
		case 2:
			g, err := u.Input(m.t("通配（多个用空格分开）", "Patterns (space separated)"), InputOptions{Required: true})
			if err != nil {
				if errors.Is(err, ErrBack) {
					continue
				}
				return err
			}
			save.All, save.Include = true, strings.Fields(g)
		case 3:
			d, err := u.Input(m.t("层数（1–10）", "Levels (1-10)"), InputOptions{Default: "3", Validate: func(s string) error {
				if n, e := strconv.Atoi(s); e != nil || n < 1 || n > 10 {
					return fmt.Errorf("%s", m.t("请输入 1 到 10", "Enter 1 to 10"))
				}
				return nil
			}})
			if err != nil {
				if errors.Is(err, ErrBack) {
					continue
				}
				return err
			}
			req.Depth, _ = strconv.Atoi(d)
			req.Cursor = ""
			if err := m.call(http.MethodPost, "/shares/inspect", nil, req, &res); err != nil {
				return err
			}
			continue
		case 4:
			req.Cursor = res.NextCursor
			err := m.call(http.MethodPost, "/shares/inspect", nil, req, &res)
			req.Cursor = ""
			if err != nil {
				return err
			}
			continue
		}
		return m.saveShare(save, res.CanSaveTo)
	}
}

// saveShare 选目标并开始转存。
func (m *Menu) saveShare(req sharelink.SaveRequest, direct []string) error {
	u := m.u
	def := ""
	if len(direct) > 0 {
		def = "/" + direct[0] + "/" + m.t("转存", "Saved")
	}
	target, err := u.Input(m.t("目标目录（/<存储>/<目录>，不存在时创建）", "Target folder (/<storage>/<folder>, created if missing)"),
		InputOptions{Default: def, Required: true, Validate: func(s string) error {
			if !strings.HasPrefix(strings.TrimSpace(s), "/") || strings.Trim(s, "/") == "" {
				return fmt.Errorf("%s", m.t("请写成 /<存储>/<目录>", "Use /<storage>/<folder>"))
			}
			return nil
		}})
	if err != nil {
		return err
	}
	req.Target = strings.TrimSpace(target)
	storage := strings.SplitN(strings.Trim(req.Target, "/"), "/", 2)[0]
	same := false
	for _, d := range direct {
		if strings.EqualFold(d, storage) {
			same = true
		}
	}
	if !same {
		ok, err := u.Confirm(m.t("目标与分享不是同一网盘：会先转存到一个同网盘存储做中转，再经本机复制过去（会产生本机流量）。继续？",
			"The target is on another netdisk: entries are first saved to a same-netdisk staging storage, then copied through this machine (uses local bandwidth). Continue?"), true)
		if err != nil {
			return err
		}
		if !ok {
			return ErrBack
		}
	}
	var out struct {
		Task engine.Task `json:"task"`
	}
	if err := m.call(http.MethodPost, "/shares/save", nil, req, &out); err != nil {
		return err
	}
	u.OK(fmt.Sprintf(m.t("已开始转存，任务 %s（在「传输任务与定时任务」里查看进度）", "Saving started, task %s (see Transfers for progress)"), out.Task.ID))
	return m.pause()
}
