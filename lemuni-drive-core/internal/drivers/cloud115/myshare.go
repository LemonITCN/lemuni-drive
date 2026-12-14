package cloud115

// 自己的分享（docs/spec.md §8.5 第 5 条，docs/drivers/cloud115.md「我的分享」）：创建、列出、取消。
//
// 115 开放平台没有分享接口，走网页版接口，需要本存储填写网页 Cookie（与打开 / 转存别人的分享共用 web_cookie）。
// 没填时三个方法都返回 ErrNotSupported 并说明去哪里填。
//
// 接口（据社区资料整理，没有官方文档，需真实账号手测确认，见 manual_test.go 的 TestManualMyShare）：
//   - POST webapi.115.com/share/send：file_ids（逗号分隔）、user_id、ignore_warn=1、is_asc=1、order=file_name，
//     data 里有 share_code、receive_code（系统生成的访问码）。分享时 115 会忽略空目录，只有空目录时失败。
//   - POST webapi.115.com/share/updateshare：share_code、share_duration（天数，-1 为长期）、
//     receive_code + is_custom_code=1（自定义访问码）；action=cancel 为取消分享。
//   - GET webapi.115.com/share/slist：offset、limit、show_cancel_share=0；顶层 count 与 list（不在 data 里）。
//
// 有效期：115 按天设置。这里按档位就近取（向上取到下一个档位，保证不比要求的短）：1 天、7 天、15 天，超过 15 天或 0 为长期。
// 长期分享 115 可能要求会员，失败时原样返回 115 的提示。
// 自定义访问码：4 位字母或数字（115 网页版自定义访问码的长度），不填时用 115 生成的。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ netdisk.ShareBackend = (*backend)(nil)

// myShareCodeRe 是自定义访问码的格式。
var myShareCodeRe = regexp.MustCompile(`^[A-Za-z0-9]{4}$`)

// shareListPage 是一次 share/slist 取的条数；shareListMax 是最多列出的分享数（防止异常数据无限翻页）。
var (
	shareListPage = 100
	shareListMax  = 5000
)

// shareDays 把要求的有效期换成 115 的天数档位（-1 表示长期）。
func shareDays(d time.Duration) int {
	const day = 24 * time.Hour
	switch {
	case d <= 0:
		return -1
	case d <= day:
		return 1
	case d <= 7*day:
		return 7
	case d <= 15*day:
		return 15
	default:
		return -1
	}
}

func myShareURL(code string) string { return "https://115.com/s/" + url.PathEscape(code) }

// webMine 返回管理自己分享用的网页版客户端。
func (b *backend) webMine(ctx context.Context) (*webClient, string, error) {
	return b.web.get(ctx, noCookieMyShare)
}

func (b *backend) CreateShare(ctx context.Context, items []netdisk.Item, opt vfs.ShareOptions) (netdisk.ShareInfo, error) {
	pwd := strings.TrimSpace(opt.Password)
	if pwd != "" && !myShareCodeRe.MatchString(pwd) {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "115 网盘的访问码是 4 位字母或数字")
	}
	w, uid, err := b.webMine(ctx)
	if err != nil {
		return netdisk.ShareInfo{}, err
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	ep := currentShareEndpoints().WebAPI
	form := url.Values{"user_id": {uid}, "file_ids": {strings.Join(ids, ",")}, "ignore_warn": {"1"}, "is_asc": {"1"}, "order": {"file_name"}}
	// 重复提交会多出一个分享，不自动重试。
	env, err := w.do(ctx, http.MethodPost, ep+"/share/send", form, false)
	if err != nil {
		return netdisk.ShareInfo{}, mineErr(err)
	}
	var d struct {
		ShareCode   string  `json:"share_code"`
		ReceiveCode string  `json:"receive_code"`
		CreateTime  flexStr `json:"create_time"`
	}
	if len(env.Data) > 0 && env.Data[0] == '{' {
		_ = json.Unmarshal(env.Data, &d)
	}
	if d.ShareCode == "" {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s没有返回分享链接", name)
	}
	days := shareDays(opt.Expires)
	up := url.Values{"share_code": {d.ShareCode}, "share_duration": {strconv.Itoa(days)}}
	if pwd != "" {
		up.Set("receive_code", pwd)
		up.Set("is_custom_code", "1")
	}
	if _, err := w.do(ctx, http.MethodPost, ep+"/share/updateshare", up, true); err != nil {
		// 设置有效期或访问码失败：把刚创建的分享取消掉，不留下设置不对的分享。
		_, _ = w.do(context.WithoutCancel(ctx), http.MethodPost, ep+"/share/updateshare",
			url.Values{"share_code": {d.ShareCode}, "action": {"cancel"}}, true)
		return netdisk.ShareInfo{}, mineErr(err)
	}
	sh := netdisk.ShareInfo{FileIDs: ids}
	sh.ID = d.ShareCode
	sh.URL = myShareURL(d.ShareCode)
	sh.Password = d.ReceiveCode
	if pwd != "" {
		sh.Password = pwd
	}
	sh.Created = parseWebTime(string(d.CreateTime))
	if sh.Created.IsZero() {
		sh.Created = time.Now()
	}
	if days > 0 {
		sh.Expires = sh.Created.Add(time.Duration(days) * 24 * time.Hour)
	}
	return sh, nil
}

// slistItem 是 share/slist 的一项（字段名据社区资料，取不到的留空）。
type slistItem struct {
	ShareCode   string  `json:"share_code"`
	ReceiveCode string  `json:"receive_code"`
	CreateTime  flexStr `json:"create_time"`
	ExpireTime  flexStr `json:"expire_time"`
	FileIDs     flexStr `json:"file_ids"`
	FileID      flexStr `json:"file_id"`
}

func (b *backend) ListShares(ctx context.Context) ([]netdisk.ShareInfo, error) {
	w, _, err := b.webMine(ctx)
	if err != nil {
		return nil, err
	}
	ep := currentShareEndpoints().WebAPI
	var items []slistItem
	for off := 0; off < shareListMax; {
		q := url.Values{"offset": {strconv.Itoa(off)}, "limit": {strconv.Itoa(shareListPage)}, "show_cancel_share": {"0"}}
		_, raw, err := w.doRaw(ctx, http.MethodGet, ep+"/share/slist", q, true)
		if err != nil {
			return nil, mineErr(err)
		}
		var page struct {
			Count flexInt     `json:"count"`
			List  []slistItem `json:"list"`
			Data  struct {
				Count flexInt     `json:"count"`
				List  []slistItem `json:"list"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &page) != nil {
			return nil, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回的分享列表格式不正确", name)
		}
		list, count := page.List, int(page.Count)
		if len(list) == 0 && len(page.Data.List) > 0 {
			list, count = page.Data.List, int(page.Data.Count)
		}
		items = append(items, list...)
		off += len(list)
		if len(list) == 0 || off >= count {
			break
		}
	}
	out := make([]netdisk.ShareInfo, 0, len(items))
	var missing []int // 列表里没有文件 ID、要再查分享内容的
	for _, it := range items {
		if it.ShareCode == "" {
			continue
		}
		sh := netdisk.ShareInfo{}
		sh.ID = it.ShareCode
		sh.URL = myShareURL(it.ShareCode)
		sh.Password = it.ReceiveCode
		sh.Created = parseWebTime(string(it.CreateTime))
		if e := string(it.ExpireTime); e != "" && e != "0" && e != "-1" {
			sh.Expires = parseWebTime(e)
		}
		ids := string(it.FileIDs)
		if ids == "" {
			ids = string(it.FileID)
		}
		for _, id := range strings.Split(ids, ",") {
			if id = strings.TrimSpace(id); validID(id) && id != "0" {
				sh.FileIDs = append(sh.FileIDs, id)
			}
		}
		if len(sh.FileIDs) == 0 {
			missing = append(missing, len(out))
		}
		out = append(out, sh)
	}
	// 列表里没有被分享条目的 ID 时，用分享码查一次分享根目录（自己的分享，并发 4 个）。查不到的保持为空，由框架决定是否列出。
	if len(missing) > 0 {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for _, i := range missing {
			wg.Add(1)
			sem <- struct{}{}
			go func(sh *netdisk.ShareInfo) {
				defer wg.Done()
				defer func() { <-sem }()
				d, err := snap(ctx, w, vfs.ShareRef{ID: sh.ID, Password: sh.Password}, "", 0, sharePage)
				if err != nil {
					return
				}
				for _, e := range d.List {
					id := string(e.Fid)
					if id == "" {
						id = string(e.Cid)
					}
					if validID(id) {
						sh.FileIDs = append(sh.FileIDs, id)
					}
				}
			}(&out[i])
		}
		wg.Wait()
	}
	return out, nil
}

func (b *backend) CancelShare(ctx context.Context, id string) error {
	if strings.Contains(id, ",") {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享 ID 格式不正确")
	}
	w, _, err := b.webMine(ctx)
	if err != nil {
		return err
	}
	_, err = w.do(ctx, http.MethodPost, currentShareEndpoints().WebAPI+"/share/updateshare",
		url.Values{"share_code": {id}, "action": {"cancel"}}, true)
	return mineErr(err)
}

// mineErr 调整管理自己分享时的错误归类：classifyShare 是按「打开别人的分享」写的，
// 提到访问码的错误在这里是自定义访问码不被接受，不是要用户输入访问码。
func mineErr(err error) error {
	if err != nil && vfs.KindOf(err) == vfs.ErrSharePassword {
		return vfs.Errorf("share", "", vfs.ErrInvalidConfig, "%s不接受这个访问码（访问码是 4 位字母或数字）", name)
	}
	return err
}
