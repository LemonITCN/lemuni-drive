package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 交互菜单「生成访问链接」「导出访问链接」（docs/spec.md §8.5）：只在驱动声明了 public_link 的存储里出现。

// noteStorages 记下列表里存储条目（根目录、远程服务器目录）的驱动，供判断链接能力。
func (m *Menu) noteStorages(dir string, list []engine.Entry) {
	for _, e := range list {
		if e.Kind == "storage" && e.Driver != "" {
			if m.storageDrivers == nil {
				m.storageDrivers = map[string]string{}
			}
			m.storageDrivers[joinPath(dir, e.Name)] = e.Driver
		}
	}
}

// linkCap 判断路径 p 所在存储的驱动是否声明了链接能力 c。
func (m *Menu) linkCap(p, c string) bool {
	best, drv := "", ""
	for prefix, d := range m.storageDrivers {
		if (p == prefix || strings.HasPrefix(p, prefix+"/")) && len(prefix) > len(best) {
			best, drv = prefix, d
		}
	}
	if drv == "" {
		return false
	}
	if m.driverLinks == nil {
		list, err := m.c.Drivers(m.ctx)
		if err != nil {
			return false // 下次再查
		}
		m.driverLinks = map[string][]string{}
		for _, d := range list {
			m.driverLinks[d.ID] = d.Links
		}
	}
	return slices.Contains(m.driverLinks[drv], c)
}

func linkKind(m *Menu, k string) string {
	switch k {
	case vfs.LinkDomainDefault:
		return m.t("默认域名", "Default domain")
	case vfs.LinkDomainAccelerate:
		return m.t("全球加速域名", "Acceleration domain")
	case vfs.LinkDomainCustomOrigin:
		return m.t("自定义源站域名", "Custom origin domain")
	case vfs.LinkDomainWebsite:
		return m.t("静态网站域名", "Static website domain")
	case vfs.LinkDomainCDN:
		return m.t("CDN 加速域名", "CDN domain")
	case vfs.LinkDomainManual:
		return m.t("手填域名", "Manual domain")
	}
	return k
}

// linkChoice 是对话里选好的域名与链接类型。
type linkChoice struct {
	Domain   string
	Signed   bool
	Expires  time.Duration
	Download bool
}

func (c linkChoice) body(p string) map[string]any {
	return map[string]any{"path": p, "domain": c.Domain, "signed": c.Signed, "expires_seconds": int64(c.Expires / time.Second), "download": c.Download}
}

// chooseLink 查权限与域名，依次问域名、链接类型、有效期。
func (m *Menu) chooseLink(p string) (linkChoice, *bool, error) {
	u := m.u
	var info api.PublicLinkInfoView
	if err := m.call(http.MethodPost, "/fs/public-link/info", nil, map[string]any{"path": p}, &info); err != nil {
		return linkChoice{}, nil, err
	}
	perm := m.t("权限未知", "Permission unknown")
	if info.Public != nil {
		perm = m.t("私有读", "Private read")
		if *info.Public {
			perm = m.t("公共读", "Public read")
		}
	}
	u.Println(Sanitize(p) + "  " + u.Dim(perm))
	for i, w := range info.Warnings {
		if u.Lang() == LangEN && i < len(info.WarningsEN) {
			w = info.WarningsEN[i]
		}
		u.Println(u.Dim(Sanitize(w)))
	}
	if len(info.Domains) == 0 {
		return linkChoice{}, nil, fmt.Errorf("%s", m.t("没有可用的访问域名", "No access domain available"))
	}
	items := make([]Item, len(info.Domains))
	def := 0
	for i, d := range info.Domains {
		note := d.Note
		if u.Lang() == LangEN && d.NoteEN != "" {
			note = d.NoteEN
		}
		items[i] = Item{Label: linkKind(m, d.Kind) + " · " + d.Host, Hint: note}
		if d.Default {
			def = i
		}
	}
	i, err := u.Select(m.t("域名", "Domain"), items, def)
	if err != nil {
		return linkChoice{}, nil, err
	}
	d := info.Domains[i]
	ch := linkChoice{Domain: d.Host}
	signedDef := info.Public == nil || !*info.Public
	if !d.Signable {
		u.Println(u.Dim(m.t("这个域名上不能生成带签名的地址，只能生成不带签名的永久地址。", "Signed links are not available on this domain; only permanent unsigned links.")))
	} else {
		def := 1
		if signedDef {
			def = 0
		}
		k, err := u.Select(m.t("链接类型", "Link type"), []Item{
			{Label: m.t("带签名（限时）", "Signed (time-limited)")}, {Label: m.t("不带签名（永久）", "Unsigned (permanent)")}}, def)
		if err != nil {
			return linkChoice{}, nil, err
		}
		ch.Signed = k == 0
	}
	if ch.Signed {
		max := time.Duration(info.MaxExpiresSeconds) * time.Second
		for {
			s, err := u.Input(m.t("有效期（如 40m、2h、7d）", "Lifetime (e.g. 40m, 2h, 7d)"), InputOptions{Default: "1h", Required: true})
			if err != nil {
				return linkChoice{}, nil, err
			}
			d, ok := parseLifetime(s)
			switch {
			case !ok:
				u.Println(u.Yellow(m.t("有效期不正确，例如 40m、2h、7d", "Invalid lifetime, e.g. 40m, 2h, 7d")))
				continue
			case max > 0 && d > max:
				u.Println(u.Yellow(fmt.Sprintf(m.t("最长 %s", "At most %s"), max)))
				continue
			}
			ch.Expires = d
			break
		}
		dl, err := u.Confirm(m.t("下载时作为附件", "Download as attachment"), false)
		if err != nil {
			return linkChoice{}, nil, err
		}
		ch.Download = dl
	}
	return ch, info.Public, nil
}

// parseLifetime 解析有效期：Nm、Nh、Nd 或 Go 时长写法。
func parseLifetime(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		v, err := strconv.Atoi(n)
		if err != nil || v <= 0 {
			return 0, false
		}
		return time.Duration(v) * 24 * time.Hour, true
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Second {
		return 0, false
	}
	return d, true
}

// publicLink 是文件菜单「生成访问链接」。
func (m *Menu) publicLink(p string) error {
	u := m.u
	ch, _, err := m.chooseLink(p)
	if err != nil {
		return err
	}
	var out api.PublicLinkView
	if err := m.call(http.MethodPost, "/fs/public-link", nil, ch.body(p), &out); err != nil {
		return err
	}
	if !out.Signed && out.Public != nil && !*out.Public {
		u.Println(u.Yellow(m.t("这个文件是私有读，不带签名的地址别人打不开。", "This file is private; others cannot open an unsigned link.")))
	}
	u.Println(out.URL)
	if out.Expires != nil {
		u.Println(u.Dim(fmt.Sprintf(m.t("将于 %s 过期", "Expires at %s"), Time(*out.Expires))))
	}
	u.ShowQR(out.URL)
	return nil
}

// exportLinks 是目录里的「导出访问链接」：结果写到本机文件。
func (m *Menu) exportLinks(dir string) error {
	u := m.u
	ch, _, err := m.chooseLink(dir)
	if err != nil {
		return err
	}
	f, err := u.Select(m.t("格式", "Format"), []Item{{Label: m.t("文本（每行一个地址）", "Text (one URL per line)")}, {Label: "CSV"}}, 0)
	if err != nil {
		return err
	}
	format := "txt"
	if f == 1 {
		format = "csv"
	}
	rec, err := u.Confirm(m.t("包括子文件夹", "Include subfolders"), true)
	if err != nil {
		return err
	}
	name := vfs.Base(dir)
	if name == "" || name == "/" {
		name = "links"
	}
	def := name + "-links." + format
	if wd, err := os.Getwd(); err == nil {
		def = filepath.Join(wd, def)
	}
	local, err := u.Input(m.t("保存到", "Save to"), InputOptions{Default: def, Required: true})
	if err != nil {
		return err
	}
	local = ExpandHome(local)
	body := ch.body(dir)
	body["format"] = format
	body["recursive"] = rec
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Minute)
	defer cancel()
	resp, err := m.c.Do(ctx, http.MethodPost, "/fs/public-link/export", nil, bytes.NewReader(b), http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, err := os.Create(local)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, resp.Body)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(local)
		return err
	}
	count := resp.Header.Get(api.HeaderExportCount)
	u.OK(fmt.Sprintf(m.t("已导出 %s 个地址到 %s", "Exported %s URLs to %s"), count, local))
	if strings.EqualFold(resp.Header.Get(api.HeaderExportTruncated), "true") {
		u.Println(u.Yellow(fmt.Sprintf(m.t("文件太多，只导出了前 %s 个", "Too many files; only the first %s were exported"), count)))
	}
	return nil
}
