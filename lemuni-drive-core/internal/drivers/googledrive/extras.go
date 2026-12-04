package googledrive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Quota 实现 vfs.Quotaer（about.storageQuota；不限容量的账户没有 limit）。共享云端硬盘没有容量信息。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	if s.driveID != "" {
		return vfs.Quota{}, vfs.Errorf("quota", "/", vfs.ErrNotSupported, "共享云端硬盘没有单独的容量信息")
	}
	var a struct {
		Q struct {
			Limit string `json:"limit"`
			Usage string `json:"usage"`
			Trash string `json:"usageInDriveTrash"`
		} `json:"storageQuota"`
	}
	if err := s.jsonCall(ctx, "quota", "/", http.MethodGet, s.ep.API+"/about?fields=storageQuota", nil, &a); err != nil {
		return vfs.Quota{}, err
	}
	num := func(v string) int64 {
		if v == "" {
			return -1
		}
		var n int64
		if _, err := fmt.Sscan(v, &n); err != nil {
			return -1
		}
		return n
	}
	q := vfs.Quota{Total: num(a.Q.Limit), Used: num(a.Q.Usage), Trash: num(a.Q.Trash), Free: -1}
	if q.Total >= 0 && q.Used >= 0 {
		q.Free = max(q.Total-q.Used, 0)
	}
	return q, nil
}

// Hash 实现 vfs.Hasher（Drive 给出 md5Checksum / sha1Checksum / sha256Checksum）。
func (s *Storage) Hash(ctx context.Context, p, algo string) (string, error) {
	if algo != vfs.HashMD5 && algo != vfs.HashSHA1 && algo != vfs.HashSHA256 {
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "Google 云端硬盘不提供 %s", algo)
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
	return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "Google 云端硬盘没有给出该文件的 %s", algo)
}

// pathOf 由条目 ID 沿父文件夹向上拼出规范路径；不在根文件夹下返回 false。
func (s *Storage) pathOf(ctx context.Context, f *gfile, seen map[string]string) (string, bool) {
	root, err := s.resolve(ctx, "search", "/")
	if err != nil {
		return "", false
	}
	var segs []string
	cur := f
	for depth := 0; depth < 64; depth++ {
		if cur.ID == root.ID {
			c, err := vfs.CleanPath("/" + strings.Join(segs, "/"))
			if err == nil && f.isDir() {
				seen[f.ID] = c
			}
			return c, err == nil
		}
		if vfs.ValidName(cur.Name) != nil || len(cur.Parents) == 0 {
			return "", false
		}
		segs = append([]string{cur.Name}, segs...)
		pid := cur.Parents[0]
		if pid == root.ID {
			cur = root
			continue
		}
		if pp, ok := seen[pid]; ok {
			if pp == "" {
				return "", false
			}
			c, err := vfs.CleanPath(pp + "/" + strings.Join(segs, "/"))
			return c, err == nil
		}
		pf, err := s.getFile(ctx, "search", "", pid)
		if err != nil || pf.Trashed {
			return "", false
		}
		cur = pf
	}
	return "", false
}

// Search 实现 vfs.Searcher（files.list 的 name contains，再沿父文件夹算出路径并按目录过滤）。
func (s *Storage) Search(ctx context.Context, q vfs.SearchQuery) (vfs.ListPage, error) {
	if strings.TrimSpace(q.Name) == "" {
		return vfs.ListPage{}, vfs.Errorf("search", q.Dir, vfs.ErrNotSupported, "Google 云端硬盘搜索需要关键字")
	}
	dir := q.Dir
	if dir == "" {
		dir = "/"
	}
	token, _ := strings.CutPrefix(q.Cursor, cursorPrefix)
	size := q.Limit
	if size <= 0 || size > 1000 {
		size = 200
	}
	query := fmt.Sprintf("name contains '%s' and trashed = false", escapeQ(q.Name))
	if !q.Recursive {
		d, err := s.resolve(ctx, "search", dir)
		if err != nil {
			return vfs.ListPage{}, err
		}
		query += fmt.Sprintf(" and '%s' in parents", escapeQ(d.ID))
	}
	fl, err := s.query(ctx, "search", dir, query, size, token, "")
	if err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Entries: []vfs.Entry{}}
	seen := map[string]string{}
	name := strings.ToLower(q.Name)
	for i := range fl.Files {
		f := &fl.Files[i]
		if !f.visible() || !strings.Contains(strings.ToLower(f.Name), name) {
			continue
		}
		p, ok := s.pathOf(ctx, f, seen)
		if !ok || !vfs.IsUnder(p, dir) || p == dir {
			continue
		}
		pg.Entries = append(pg.Entries, entryOf(p, f))
	}
	if fl.NextPageToken != "" {
		pg.Next = cursorPrefix + fl.NextPageToken
	}
	return pg, nil
}

// ---------------- 回收站 ----------------

// Trash 实现 vfs.Trasher（trashed=true），返回文件 ID。
func (s *Storage) Trash(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	var id string
	err := s.withFile(ctx, "trash", p, func(f *gfile) error {
		id = f.ID
		return s.jsonCall(ctx, "trash", p, http.MethodPatch, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID), url.Values{"fields": {"id"}}),
			map[string]any{"trashed": true}, nil)
	})
	s.cache.invalidate(p)
	if err != nil {
		return "", err
	}
	return id, nil
}

// Restore 实现 vfs.Trasher（trashed=false，回到原文件夹）。
func (s *Storage) Restore(ctx context.Context, id string) error {
	if !idRe.MatchString(id) {
		return vfs.Errorf("restore", "", vfs.ErrInvalidPath, "回收站条目标识不正确")
	}
	return s.jsonCall(ctx, "restore", "", http.MethodPatch, s.apiURL(s.ep.API, "/files/"+url.PathEscape(id), url.Values{"fields": {"id"}}),
		map[string]any{"trashed": false}, nil)
}

// Purge 实现 vfs.Trasher（files.delete）。条目已经不在时视为成功。
func (s *Storage) Purge(ctx context.Context, id string) error {
	if !idRe.MatchString(id) {
		return vfs.Errorf("purge", "", vfs.ErrInvalidPath, "回收站条目标识不正确")
	}
	resp, err := s.call(ctx, "purge", "", http.MethodDelete, s.apiURL(s.ep.API, "/files/"+url.PathEscape(id), nil), nil, "", nil)
	if errors.Is(err, vfs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// ---------------- 分享 ----------------

const anyonePerm = "anyoneWithLink"

// CreateShare 实现 vfs.Sharer：给条目加「知道链接的任何人可查看」权限，返回网页链接。
// Google 的公开链接不支持提取码与有效期。一次只能分享一个条目。
func (s *Storage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	if len(paths) != 1 {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "Google 云端硬盘一次只能分享一个文件或文件夹")
	}
	if opt.Password != "" || opt.Expires > 0 {
		return vfs.Share{}, vfs.Errorf("share", paths[0], vfs.ErrNotSupported, "Google 云端硬盘的公开链接不支持提取码与有效期")
	}
	p := paths[0]
	var sh vfs.Share
	err := s.withFile(ctx, "share", p, func(f *gfile) error {
		body := map[string]any{"type": "anyone", "role": "reader", "allowFileDiscovery": false}
		if err := s.jsonCall(ctx, "share", p, http.MethodPost, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID)+"/permissions", nil), body, nil); err != nil {
			return err
		}
		var lf gfile
		if err := s.jsonCall(ctx, "share", p, http.MethodGet, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID), url.Values{"fields": {"id,webViewLink"}}), nil, &lf); err != nil {
			return err
		}
		sh = vfs.Share{ID: f.ID, URL: lf.WebViewLink, Paths: []string{p}, Created: s.now()}
		return nil
	})
	return sh, err
}

// ListShares 实现 vfs.Sharer：列出「知道链接的任何人可查看」的条目（只返回根文件夹下的）。
func (s *Storage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	out := []vfs.Share{}
	token := ""
	seen := map[string]string{}
	for i := 0; i < 50; i++ {
		v := url.Values{"q": {"visibility = 'anyoneWithLink' and trashed = false"}, "pageSize": {"200"},
			"fields": {"nextPageToken,files(" + fileFields + ",webViewLink)"}}
		if token != "" {
			v.Set("pageToken", token)
		}
		var fl fileList
		if err := s.jsonCall(ctx, "share", "", http.MethodGet, s.ep.API+"/files?"+s.listParams(v).Encode(), nil, &fl); err != nil {
			return nil, err
		}
		for j := range fl.Files {
			f := &fl.Files[j]
			p, ok := s.pathOf(ctx, f, seen)
			if !ok || !f.visible() {
				continue
			}
			out = append(out, vfs.Share{ID: f.ID, URL: f.WebViewLink, Paths: []string{p}})
		}
		if fl.NextPageToken == "" {
			break
		}
		token = fl.NextPageToken
	}
	return out, nil
}

// CancelShare 实现 vfs.Sharer：删除「知道链接的任何人」权限（标识是文件 ID）。
func (s *Storage) CancelShare(ctx context.Context, id string) error {
	if !idRe.MatchString(id) {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享标识不正确")
	}
	resp, err := s.call(ctx, "share", "", http.MethodDelete, s.apiURL(s.ep.API, "/files/"+url.PathEscape(id)+"/permissions/"+anyonePerm, nil), nil, "", nil)
	if errors.Is(err, vfs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Test 实现 vfs.Tester。
func (s *Storage) Test(ctx context.Context) error {
	if _, err := s.account(ctx); err != nil {
		return err
	}
	_, err := s.Stat(ctx, "/")
	return err
}
