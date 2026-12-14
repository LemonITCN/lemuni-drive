package cloud115

// 我的分享：在分享模拟服务端（share_test.go 的 sfake）上加 share/send、share/updateshare、share/slist，
// 覆盖创建（多条目、有效期档位、自定义 / 系统访问码）、设置失败时撤销、列表分页与补查条目、取消、没填 Cookie、账号不一致。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type mshare struct {
	code, pwd string
	ids       []string
	days      int
	created   int64
	cancelled bool
	listIDs   bool // slist 里是否带 file_ids（不带时驱动要用 share/snap 补查）
}

type mineFake struct {
	shares         []*mshare
	sends          []map[string]string
	updates        []map[string]string
	slists         int
	rejectLongTerm bool // 模拟非会员不能设长期
}

func (m *mineFake) find(code string) *mshare {
	for _, s := range m.shares {
		if s.code == code && !s.cancelled {
			return s
		}
	}
	return nil
}

func (m *mineFake) handle(sf *sfake) func(w http.ResponseWriter, r *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		v := r.Form.Get
		switch r.URL.Path {
		case "/web/share/send":
			if r.Method != http.MethodPost || sf.uid(r) == "" {
				sreply(w, false, 990001, "请先登录", nil)
				return true
			}
			m.sends = append(m.sends, map[string]string{"file_ids": v("file_ids"), "user_id": v("user_id"), "ignore_warn": v("ignore_warn")})
			sh := &mshare{code: "swmine" + strconv.Itoa(len(m.shares)+1), pwd: "sy" + strconv.Itoa(10+len(m.shares)),
				ids: strings.Split(v("file_ids"), ","), days: 15, created: 1765000000, listIDs: true}
			m.shares = append(m.shares, sh)
			sreply(w, true, 0, "", map[string]any{"share_code": sh.code, "receive_code": sh.pwd, "share_title": "x",
				"create_time": strconv.FormatInt(sh.created, 10)})
		case "/web/share/updateshare":
			if r.Method != http.MethodPost || sf.uid(r) == "" {
				sreply(w, false, 990001, "请先登录", nil)
				return true
			}
			m.updates = append(m.updates, map[string]string{"share_code": v("share_code"), "share_duration": v("share_duration"),
				"receive_code": v("receive_code"), "is_custom_code": v("is_custom_code"), "action": v("action")})
			sh := m.find(v("share_code"))
			if sh == nil {
				sreply(w, false, 4100010, "分享不存在", nil)
				return true
			}
			if v("action") == "cancel" {
				sh.cancelled = true
				sreply(w, true, 0, "", nil)
				return true
			}
			if d := v("share_duration"); d != "" {
				if d == "-1" && m.rejectLongTerm {
					sreply(w, false, 4100025, "开通会员即可设置长期分享", nil)
					return true
				}
				sh.days, _ = strconv.Atoi(d)
			}
			if rc := v("receive_code"); rc != "" {
				if len(rc) != 4 {
					sreply(w, false, 4100030, "访问码格式不正确", nil)
					return true
				}
				sh.pwd = rc
			}
			sreply(w, true, 0, "", nil)
		case "/web/share/slist":
			m.slists++
			if sf.uid(r) == "" {
				sreply(w, false, 990001, "请先登录", nil)
				return true
			}
			var live []*mshare
			for _, s := range m.shares {
				if !s.cancelled {
					live = append(live, s)
				}
			}
			off, _ := strconv.Atoi(v("offset"))
			lim, _ := strconv.Atoi(v("limit"))
			end := min(off+lim, len(live))
			list := []map[string]any{}
			for _, s := range live[min(off, len(live)):end] {
				it := map[string]any{"share_code": s.code, "receive_code": s.pwd, "share_title": "x", "share_state": "1",
					"create_time": strconv.FormatInt(s.created, 10)}
				if s.days > 0 {
					it["expire_time"] = s.created + int64(s.days)*86400
				} else {
					it["expire_time"] = -1
				}
				if s.listIDs {
					it["file_ids"] = strings.Join(s.ids, ",")
				}
				list = append(list, it)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"state": true, "count": len(live), "list": list})
		case "/web/share/snap":
			sh := m.find(v("share_code"))
			if sh == nil {
				return false // 交给内置的（别人的分享）
			}
			if v("receive_code") != sh.pwd {
				sreply(w, false, 4100013, "访问码错误", nil)
				return true
			}
			list := []map[string]any{}
			for _, id := range sh.ids {
				n, ok := sf.recv.disk.Get(id)
				if !ok {
					continue
				}
				if n.Dir {
					list = append(list, map[string]any{"cid": id, "n": n.Name})
				} else {
					list = append(list, map[string]any{"fid": id, "cid": n.Parent, "n": n.Name, "s": len(n.Data)})
				}
			}
			sreply(w, true, 0, "", map[string]any{"count": len(list), "list": list})
		default:
			return false
		}
		return true
	}
}

func newMineFake(t *testing.T) (*fake, *sfake, *mineFake) {
	f := newFake(t)
	sf := newShareFake(t, f)
	m := &mineFake{}
	sf.extra = m.handle(sf)
	return f, sf, m
}

func TestShareDays(t *testing.T) {
	h := time.Hour
	cases := map[time.Duration]int{0: -1, -h: -1, 40 * time.Minute: 1, 24 * h: 1, 25 * h: 7, 7 * 24 * h: 7, 8 * 24 * h: 15,
		15 * 24 * h: 15, 16 * 24 * h: -1, 365 * 24 * h: -1}
	for d, want := range cases {
		if got := shareDays(d); got != want {
			t.Errorf("shareDays(%v) = %d，应为 %d", d, got, want)
		}
	}
}

func TestMyShareCreateListCancel(t *testing.T) {
	f, _, m := newMineFake(t)
	docs, _ := f.disk.Mkdir("0", "docs")
	_, _ = f.disk.CreateFile(docs.ID, "in.txt", []byte("in"), false)
	a, _ := f.disk.CreateFile("0", "a.txt", []byte("aaa"), false)
	st := shareStorage(t, f, "UID=1001_a; CID=c; SEID=s", "1001")
	sh := st.(vfs.Sharer)
	ctx := context.Background()

	// 自定义访问码 + 40 分钟（取 1 天档）
	s1, err := sh.CreateShare(ctx, []string{"/docs", "/a.txt"}, vfs.ShareOptions{Expires: 40 * time.Minute, Password: "Ab12"})
	if err != nil {
		t.Fatalf("CreateShare: %v", err)
	}
	if len(m.sends) != 1 || m.sends[0]["file_ids"] != docs.ID+","+a.ID || m.sends[0]["user_id"] != "1001" || m.sends[0]["ignore_warn"] != "1" {
		t.Fatalf("share/send 参数不对：%+v", m.sends)
	}
	u := m.updates[0]
	if u["share_duration"] != "1" || u["receive_code"] != "Ab12" || u["is_custom_code"] != "1" || u["share_code"] != s1.ID {
		t.Fatalf("share/updateshare 参数不对：%+v", u)
	}
	if s1.ID != "swmine1" || s1.URL != "https://115.com/s/swmine1" || s1.Password != "Ab12" ||
		!slices.Equal(s1.Paths, []string{"/docs", "/a.txt"}) {
		t.Fatalf("分享结果不对：%+v", s1)
	}
	if s1.Expires.Sub(s1.Created) != 24*time.Hour || s1.Created.Unix() != 1765000000 {
		t.Fatalf("有效期不对：created=%v expires=%v", s1.Created, s1.Expires)
	}

	// 永久 + 系统访问码；这一条 slist 不带 file_ids，驱动要用 share/snap 补查
	s2, err := sh.CreateShare(ctx, []string{"/a.txt"}, vfs.ShareOptions{})
	if err != nil {
		t.Fatalf("CreateShare 永久：%v", err)
	}
	u = m.updates[len(m.updates)-1]
	if u["share_duration"] != "-1" || u["receive_code"] != "" || u["is_custom_code"] != "" {
		t.Fatalf("永久分享的 updateshare 参数不对：%+v", u)
	}
	if s2.Password != "sy11" || !s2.Expires.IsZero() {
		t.Fatalf("永久分享结果不对：%+v", s2)
	}
	m.shares[1].listIDs = false

	// 10 天取 15 天档
	if _, err := sh.CreateShare(ctx, []string{"/docs/in.txt"}, vfs.ShareOptions{Expires: 10 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if u = m.updates[len(m.updates)-1]; u["share_duration"] != "15" {
		t.Fatalf("10 天应取 15 天档：%+v", u)
	}

	// 列表（分页 1 条一页）
	old := shareListPage
	shareListPage = 1
	t.Cleanup(func() { shareListPage = old })
	list, err := sh.ListShares(ctx)
	if err != nil {
		t.Fatalf("ListShares: %v", err)
	}
	if m.slists != 3 || len(list) != 3 {
		t.Fatalf("应分 3 页列出 3 个分享：slist %d 次，%+v", m.slists, list)
	}
	byID := map[string]vfs.Share{}
	for _, s := range list {
		byID[s.ID] = s
	}
	if g := byID["swmine1"]; !slices.Equal(g.Paths, []string{"/docs", "/a.txt"}) || g.Password != "Ab12" || g.Expires.Sub(g.Created) != 24*time.Hour ||
		g.URL != "https://115.com/s/swmine1" {
		t.Fatalf("第一个分享不对：%+v", g)
	}
	if g := byID["swmine2"]; !slices.Equal(g.Paths, []string{"/a.txt"}) || !g.Expires.IsZero() {
		t.Fatalf("补查条目的分享不对：%+v", g)
	}
	if g := byID["swmine3"]; !slices.Equal(g.Paths, []string{"/docs/in.txt"}) || g.Expires.Sub(g.Created) != 15*24*time.Hour {
		t.Fatalf("第三个分享不对：%+v", g)
	}

	// 取消
	if err := sh.CancelShare(ctx, "swmine2"); err != nil {
		t.Fatalf("CancelShare: %v", err)
	}
	if u = m.updates[len(m.updates)-1]; u["action"] != "cancel" || u["share_code"] != "swmine2" {
		t.Fatalf("取消参数不对：%+v", u)
	}
	list, err = sh.ListShares(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("取消后应剩 2 个：%+v %v", list, err)
	}
	if err := sh.CancelShare(ctx, "a,b"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("带逗号的 ID 应拒绝：%v", err)
	}
}

func TestMyShareErrors(t *testing.T) {
	f, _, m := newMineFake(t)
	_, _ = f.disk.CreateFile("0", "a.txt", []byte("aaa"), false)
	ctx := context.Background()

	// 没填网页 Cookie：三个方法都不支持，且不发请求
	noCookie := shareStorage(t, f, "", "1001").(vfs.Sharer)
	if _, err := noCookie.CreateShare(ctx, []string{"/a.txt"}, vfs.ShareOptions{}); !errors.Is(err, vfs.ErrNotSupported) ||
		!strings.Contains(err.Error(), "网页 Cookie") {
		t.Fatalf("没填 Cookie 应为 not_supported 并说明：%v", err)
	}
	if _, err := noCookie.ListShares(ctx); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("ListShares 应为 not_supported：%v", err)
	}
	if err := noCookie.CancelShare(ctx, "swx"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("CancelShare 应为 not_supported：%v", err)
	}
	if len(m.sends)+len(m.updates)+m.slists != 0 {
		t.Fatal("没填 Cookie 时不应发请求")
	}

	// Cookie 是别的账号
	other := shareStorage(t, f, "UID=2002_b", "1001").(vfs.Sharer)
	if _, err := other.ListShares(ctx); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("Cookie 与存储不是同一账号应报 invalid_config：%v", err)
	}
	// Cookie 失效
	expired := shareStorage(t, f, "UID=9999_x", "1001").(vfs.Sharer)
	if _, err := expired.ListShares(ctx); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("Cookie 失效应报 auth_expired：%v", err)
	}

	sh := shareStorage(t, f, "UID=1001_a", "1001").(vfs.Sharer)
	// 访问码格式不对：本地拦下
	if _, err := sh.CreateShare(ctx, []string{"/a.txt"}, vfs.ShareOptions{Password: "abc"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("3 位访问码应报 invalid_config：%v", err)
	}
	if len(m.sends) != 0 {
		t.Fatal("访问码格式不对时不应创建分享")
	}
	// 非会员设长期失败：报错并撤销刚创建的分享
	m.rejectLongTerm = true
	if _, err := sh.CreateShare(ctx, []string{"/a.txt"}, vfs.ShareOptions{}); err == nil || !strings.Contains(err.Error(), "会员") {
		t.Fatalf("长期分享被拒应报错：%v", err)
	}
	if len(m.shares) != 1 || !m.shares[0].cancelled {
		t.Fatalf("设置失败后应撤销刚创建的分享：%+v", m.shares[0])
	}
	if list, err := sh.ListShares(ctx); err != nil || len(list) != 0 {
		t.Fatalf("撤销后列表应为空：%+v %v", list, err)
	}
	// 不存在的路径
	if _, err := sh.CreateShare(ctx, []string{"/nope"}, vfs.ShareOptions{}); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在的路径应报 not_exist：%v", err)
	}
}

func TestDriverDeclaresShare(t *testing.T) {
	if !slices.Contains(driver{}.Info().Links, vfs.LinkCapShare) {
		t.Fatal("115 应声明 share 能力")
	}
}
