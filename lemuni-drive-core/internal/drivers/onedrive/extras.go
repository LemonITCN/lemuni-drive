package onedrive

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Link 实现 vfs.Linker：Graph 给的预授权下载地址（有效期约 1 小时，不需要令牌）。
func (s *Storage) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	it, err := s.statDrive(ctx, "link", p, s.drivePath(p))
	if err != nil {
		return vfs.Link{}, err
	}
	if it.isDir() {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrIsDir, "是目录")
	}
	if it.DownloadURL == "" {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrNotSupported, "OneDrive 没有给出下载地址")
	}
	return vfs.Link{URL: it.DownloadURL, Expires: s.now().Add(30 * time.Minute)}, nil
}

// Quota 实现 vfs.Quotaer。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.Quota{}, err
	}
	if d.Quota == nil {
		return vfs.Quota{}, vfs.Errorf("quota", "/", vfs.ErrNotSupported, "这个驱动器没有容量信息")
	}
	return vfs.Quota{Total: d.Quota.Total, Used: d.Quota.Used, Free: d.Quota.Remaining, Trash: d.Quota.Deleted}, nil
}

// Hash 实现 vfs.Hasher：OneDrive 个人版给出 SHA1 / SHA256，工作学校账户一般只有 quickXorHash。
func (s *Storage) Hash(ctx context.Context, p, algo string) (string, error) {
	if algo != vfs.HashSHA1 && algo != vfs.HashSHA256 {
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "OneDrive 不提供 %s", algo)
	}
	e, err := s.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	if e.IsDir {
		return "", vfs.Errorf("hash", p, vfs.ErrIsDir, "是目录")
	}
	if v := e.Hashes[algo]; v != "" {
		return v, nil
	}
	return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "OneDrive 没有给出该文件的 %s", algo)
}

// Search 实现 vfs.Searcher（driveItem search，范围是目录及其子目录）。游标是下一页地址。
func (s *Storage) Search(ctx context.Context, q vfs.SearchQuery) (vfs.ListPage, error) {
	if strings.TrimSpace(q.Name) == "" {
		return vfs.ListPage{}, vfs.Errorf("search", q.Dir, vfs.ErrNotSupported, "OneDrive 搜索需要关键字")
	}
	dir := q.Dir
	if dir == "" {
		dir = "/"
	}
	u := q.Cursor
	if u != "" {
		if !strings.HasPrefix(u, s.graph+"/v1.0/") {
			return vfs.ListPage{}, vfs.Errorf("search", dir, vfs.ErrInvalidPath, "分页游标无效")
		}
	} else {
		top := q.Limit
		if top <= 0 || top > 1000 {
			top = 200
		}
		term := strings.ReplaceAll(q.Name, "'", "''")
		u = s.ref(dir) + "/search(q='" + uriEncode(term) + "')?$top=" + strconv.Itoa(top)
	}
	var lr listResp
	if err := s.jsonCall(ctx, "search", dir, http.MethodGet, u, nil, &lr); err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Entries: []vfs.Entry{}}
	name := strings.ToLower(q.Name)
	for i := range lr.Value {
		it := &lr.Value[i]
		pp := it.ParentReference.Path
		k := strings.Index(pp, "root:")
		if k < 0 || vfs.ValidName(it.Name) != nil {
			continue // 工作学校账户的搜索结果有时没有父路径，无法定位
		}
		parent, err := url.PathUnescape(pp[k+len("root:"):])
		if err != nil {
			parent = pp[k+len("root:"):]
		}
		full := strings.TrimSuffix(parent, "/") + "/" + it.Name
		if s.root != "" {
			if !vfs.IsUnder(full, s.root) || full == s.root {
				continue
			}
			full = strings.TrimPrefix(full, s.root)
		}
		cp, err := vfs.CleanPath(full)
		if err != nil || !vfs.IsUnder(cp, dir) || cp == dir {
			continue
		}
		if !strings.Contains(strings.ToLower(it.Name), name) {
			continue // 服务端按内容也会命中，这里只留名称包含关键字的
		}
		if !q.Recursive && vfs.Dir(cp) != dir {
			continue
		}
		pg.Entries = append(pg.Entries, s.entry(cp, it))
	}
	if lr.NextLink != "" && strings.HasPrefix(lr.NextLink, s.graph+"/v1.0/") {
		pg.Next = lr.NextLink
	}
	return pg, nil
}

// ---------------- 回收站 ----------------

// Trash 实现 vfs.Trasher：删除进 OneDrive 回收站，返回条目 ID。只有个人版能用接口恢复，
// 工作学校账户返回 ErrNotSupported（引擎改用 /.lemuni-trash）。
func (s *Storage) Trash(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	_, typ, err := s.driveMeta(ctx)
	if err != nil {
		return "", err
	}
	if typ != "personal" {
		return "", vfs.Errorf("trash", p, vfs.ErrNotSupported, "工作或学校账户的回收站不能通过接口恢复")
	}
	it, err := s.statDrive(ctx, "trash", p, s.drivePath(p))
	if err != nil {
		return "", err
	}
	resp, err := s.call(ctx, "trash", p, http.MethodDelete, s.itemURL(it.ID), nil, "")
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return it.ID, nil
}

func validID(id string) bool {
	return id != "" && len(id) <= 256 && driveIDRe.MatchString(id)
}

// Restore 实现 vfs.Trasher（恢复到原位置）。
func (s *Storage) Restore(ctx context.Context, id string) error {
	if !validID(id) {
		return vfs.Errorf("restore", "", vfs.ErrInvalidPath, "回收站条目标识不正确")
	}
	return s.jsonCall(ctx, "restore", "", http.MethodPost, s.itemURL(id)+"/restore", map[string]any{}, nil)
}

// Purge 实现 vfs.Trasher：从回收站永久删除。条目已经不在时视为成功。
func (s *Storage) Purge(ctx context.Context, id string) error {
	if !validID(id) {
		return vfs.Errorf("purge", "", vfs.ErrInvalidPath, "回收站条目标识不正确")
	}
	done, err := s.permanentDelete(ctx, "purge", "", id)
	if errors.Is(err, vfs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !done {
		return vfs.Errorf("purge", "", vfs.ErrNotSupported, "OneDrive 不支持从回收站永久删除这个条目，请在 OneDrive 网页版回收站里清除")
	}
	return nil
}

// ---------------- 分享 ----------------

// shareRegistry 记录本程序创建的分享（Graph 没有「列出我创建的全部分享链接」的接口），存在 CacheDir 里。
type shareRegistry struct {
	mu   sync.Mutex
	file string
	mem  []vfs.Share
}

func newShareRegistry(dir string) *shareRegistry {
	r := &shareRegistry{}
	if dir != "" {
		r.file = filepath.Join(dir, "onedrive-shares.json")
	}
	return r
}

func (r *shareRegistry) load() []vfs.Share {
	if r.file == "" {
		return append([]vfs.Share(nil), r.mem...)
	}
	data, err := os.ReadFile(r.file)
	if err != nil {
		return nil
	}
	var out []vfs.Share
	_ = json.Unmarshal(data, &out)
	return out
}

func (r *shareRegistry) store(list []vfs.Share) error {
	if r.file == "" {
		r.mem = list
		return nil
	}
	data, _ := json.Marshal(list)
	tmp := r.file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.file)
}

func (r *shareRegistry) update(f func([]vfs.Share) []vfs.Share) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.store(f(r.load()))
}

// CreateShare 实现 vfs.Sharer：匿名查看链接（createLink type=view scope=anonymous）。
// 提取码只有 OneDrive 个人版付费账户支持。一次只能分享一个条目。
func (s *Storage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	if len(paths) != 1 {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "OneDrive 一次只能分享一个文件或文件夹")
	}
	p := paths[0]
	it, err := s.statDrive(ctx, "share", p, s.drivePath(p))
	if err != nil {
		return vfs.Share{}, err
	}
	body := map[string]any{"type": "view", "scope": "anonymous"}
	if opt.Expires > 0 {
		body["expirationDateTime"] = s.now().Add(opt.Expires).UTC().Format(time.RFC3339)
	}
	if opt.Password != "" {
		body["password"] = opt.Password
	}
	var perm struct {
		ID   string `json:"id"`
		Link struct {
			WebURL string `json:"webUrl"`
		} `json:"link"`
		Expiration time.Time `json:"expirationDateTime"`
	}
	if err := s.jsonCall(ctx, "share", p, http.MethodPost, s.itemURL(it.ID)+"/createLink", body, &perm); err != nil {
		return vfs.Share{}, err
	}
	if perm.ID == "" || perm.Link.WebURL == "" {
		return vfs.Share{}, vfs.Errorf("share", p, vfs.ErrUnavailable, "OneDrive 没有返回分享链接")
	}
	sh := vfs.Share{ID: it.ID + "|" + perm.ID, URL: perm.Link.WebURL, Password: opt.Password, Paths: []string{p},
		Expires: perm.Expiration, Created: s.now()}
	if err := s.shares.update(func(l []vfs.Share) []vfs.Share { return append(l, sh) }); err != nil && s.log != nil {
		s.log.Warn("OneDrive 分享记录保存失败", "err", err.Error())
	}
	return sh, nil
}

// ListShares 实现 vfs.Sharer：列出本程序创建、仍未过期的分享。
func (s *Storage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	now := s.now()
	var out []vfs.Share
	err := s.shares.update(func(l []vfs.Share) []vfs.Share {
		kept := l[:0]
		for _, sh := range l {
			if !sh.Expires.IsZero() && sh.Expires.Before(now) {
				continue
			}
			kept = append(kept, sh)
		}
		out = append(out, kept...)
		return kept
	})
	if out == nil {
		out = []vfs.Share{}
	}
	return out, err
}

// CancelShare 实现 vfs.Sharer：删除分享链接对应的权限。
func (s *Storage) CancelShare(ctx context.Context, id string) error {
	itemID, permID, ok := strings.Cut(id, "|")
	if !ok || !validID(itemID) || permID == "" || len(permID) > 256 || strings.ContainsAny(permID, "/?#") {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享标识不正确")
	}
	resp, err := s.call(ctx, "share", "", http.MethodDelete, s.itemURL(itemID)+"/permissions/"+uriEncode(permID), nil, "")
	if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	if resp != nil {
		resp.Body.Close()
	}
	return s.shares.update(func(l []vfs.Share) []vfs.Share {
		kept := l[:0]
		for _, sh := range l {
			if sh.ID != id {
				kept = append(kept, sh)
			}
		}
		return kept
	})
}

// Test 实现 vfs.Tester：读驱动器信息并确认根目录存在。
func (s *Storage) Test(ctx context.Context) error {
	if _, err := s.drive(ctx); err != nil {
		return err
	}
	_, err := s.Stat(ctx, "/")
	return err
}

// NativeTrash 见 vfs.NativeTrashChecker：只有个人账户的回收站能通过接口恢复。
func (s *Storage) NativeTrash(ctx context.Context, _ string) bool {
	_, typ, err := s.driveMeta(ctx)
	return err == nil && typ == "personal"
}
