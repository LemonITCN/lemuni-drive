package quarkfake

// 别人分享给我们的链接：分享方的文件在单独的 SharerDisk 里；分享页接口（token、detail）不需要登录，
// 转存（save）需要登录，结果复制进账号自己的 Disk。错误文案按网页端的说法模拟，驱动按文案归类。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/fakedisk"
)

// PubShare 是一个别人的分享。
type PubShare struct {
	// Pwd 是提取码（空表示不需要）。
	Pwd   string
	Title string
	Owner string
	// Fids 是分享根下的条目（SharerDisk 里的 ID）。
	Fids []string
	// State："" 正常；expired 过期；cancelled 已取消；banned 违规屏蔽。
	State string
	// NeedLogin 为 true 表示不登录不能查看。
	NeedLogin bool
}

type shareState struct {
	// SharerDisk 是分享者的网盘。
	SharerDisk *fakedisk.Disk
	// Verify 为 true 时分享页接口要求人工验证（风控）。
	Verify bool
	// SaveLimit 是单次转存的条目上限（模拟非会员权益，0 表示不限）。
	SaveLimit int
	// SaveFail 非空时转存任务以这个说明失败。
	SaveFail string
	// NameOverride 让分享列表把某个 fid 显示成指定名字（构造同目录重名）。
	NameOverride map[string]string
	// SaveRequests 记录每次转存请求的条目数。
	SaveRequests []int

	pub     map[string]*PubShare
	stokens map[string]string // stoken → pwd_id
	stokenN int
}

func (f *Fake) initShares() {
	f.SharerDisk = fakedisk.New("s0", 900000)
	f.pub = map[string]*PubShare{}
	f.stokens = map[string]string{}
	f.NameOverride = map[string]string{}
}

// AddPublicShare 登记一个分享（id 是 pwd_id）。
func (f *Fake) AddPublicShare(id string, s PubShare) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := s
	f.pub[id] = &cp
}

// SetShareState 改变分享状态（expired / cancelled / banned / ""）。
func (f *Fake) SetShareState(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.pub[id]; s != nil {
		s.State = state
	}
}

// ExpireStokens 让已签发的全部分享令牌失效。
func (f *Fake) ExpireStokens() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stokens = map[string]string{}
}

func (f *Fake) shareErr(s *PubShare) (int, string) {
	switch s.State {
	case "expired":
		return 41004, "分享地址已失效"
	case "cancelled":
		return 41011, "分享者已取消该分享"
	case "banned":
		return 41012, "该分享涉及违规内容，已被屏蔽"
	}
	return 0, ""
}

// sharePage 处理不需要登录的分享页接口；不是这些接口时返回 false。
func (f *Fake) sharePage(w http.ResponseWriter, r *http.Request) bool {
	switch strings.TrimPrefix(r.URL.Path, "/1/clouddrive") {
	case "/share/sharepage/token":
		var b struct {
			PwdID    string `json:"pwd_id"`
			Passcode string `json:"passcode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.Verify {
			reply(w, 41019, "访问异常，请完成安全验证", nil, nil)
			return true
		}
		s := f.pub[b.PwdID]
		if s == nil {
			reply(w, 41006, "分享不存在", nil, nil)
			return true
		}
		if code, msg := f.shareErr(s); code != 0 {
			reply(w, code, msg, nil, nil)
			return true
		}
		if s.NeedLogin && !f.loggedInLocked(r) {
			reply(w, 31001, "require login [guest]", nil, nil)
			return true
		}
		if s.Pwd != "" && b.Passcode == "" {
			reply(w, 41007, "需要提取码", nil, nil)
			return true
		}
		if s.Pwd != "" && b.Passcode != s.Pwd {
			reply(w, 41008, "提取码错误", nil, nil)
			return true
		}
		f.stokenN++
		tok := fmt.Sprintf("stoken-%d", f.stokenN)
		f.stokens[tok] = b.PwdID
		ok(w, map[string]any{"stoken": tok, "title": htmlEscape(s.Title), "author": map[string]any{"nick_name": s.Owner},
			"expired_type": 1, "expired_at": int64(4102444800000)})
		return true
	case "/share/sharepage/detail":
		q := r.URL.Query()
		f.mu.Lock()
		s, items, code, msg := f.shareDir(q.Get("pwd_id"), q.Get("stoken"), q.Get("pdir_fid"))
		f.mu.Unlock()
		if code != 0 {
			reply(w, code, msg, nil, nil)
			return true
		}
		page, _ := strconv.Atoi(q.Get("_page"))
		size, _ := strconv.Atoi(q.Get("_size"))
		if page < 1 || size < 1 || size > 100 {
			reply(w, 1, "bad page", nil, nil)
			return true
		}
		pg, _ := fakedisk.Paginate(items, (page-1)*size, size)
		list := []map[string]any{}
		for _, n := range pg {
			list = append(list, f.shareFileJSON(n))
		}
		data := map[string]any{"list": list}
		if q.Get("_fetch_share") == "1" {
			data["share"] = map[string]any{"title": s.Title, "created_at": time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC).UnixMilli(),
				"expired_at": int64(4102444800000), "file_num": f.countFiles(s)}
		}
		okMeta(w, data, map[string]any{"_total": len(items), "_page": page, "_size": size, "_count": len(list)})
		return true
	}
	return false
}

func (f *Fake) loggedInLocked(r *http.Request) bool {
	c, err := r.Cookie("__pus")
	return err == nil && f.sessions[c.Value]
}

func (f *Fake) shareFileJSON(n fakedisk.Node) map[string]any {
	m := fileJSON(n)
	if name, ok := f.NameOverride[n.ID]; ok {
		m["file_name"] = htmlEscape(name)
	}
	m["share_fid_token"] = "ft-" + n.ID
	if !n.Dir {
		m["thumbnail"] = "https://thumb.example/" + n.ID
	}
	delete(m, "pdir_fid")
	return m
}

// inShare 判断 fid 是否在分享里（是分享根条目或其后代）。
func (f *Fake) inShare(s *PubShare, fid string) bool {
	for i := 0; i < 1000; i++ {
		for _, r := range s.Fids {
			if r == fid {
				return true
			}
		}
		n, found := f.SharerDisk.Get(fid)
		if !found || n.Parent == "" || n.Parent == f.SharerDisk.Root {
			return false
		}
		fid = n.Parent
	}
	return false
}

func (f *Fake) countFiles(s *PubShare) int {
	var walk func(id string) int
	walk = func(id string) int {
		n, found := f.SharerDisk.Get(id)
		if !found {
			return 0
		}
		if !n.Dir {
			return 1
		}
		kids, _ := f.SharerDisk.Children(id)
		c := 0
		for _, k := range kids {
			c += walk(k.ID)
		}
		return c
	}
	t := 0
	for _, id := range s.Fids {
		t += walk(id)
	}
	return t
}

// shareDir 校验令牌并返回分享里某个目录的条目（持有 f.mu 时调用）。
func (f *Fake) shareDir(pwdID, stoken, pdir string) (*PubShare, []fakedisk.Node, int, string) {
	s := f.pub[pwdID]
	if s == nil {
		return nil, nil, 41006, "分享不存在"
	}
	if code, msg := f.shareErr(s); code != 0 {
		return nil, nil, code, msg
	}
	if f.stokens[stoken] != pwdID {
		return nil, nil, 41010, "stoken 已过期，请重新获取"
	}
	var items []fakedisk.Node
	if pdir == "0" || pdir == "" {
		for _, id := range s.Fids {
			if n, found := f.SharerDisk.Get(id); found {
				items = append(items, n)
			}
		}
	} else {
		n, found := f.SharerDisk.Get(pdir)
		if !found || !n.Dir || !f.inShare(s, pdir) {
			return nil, nil, 41005, "文件不存在"
		}
		items, _ = f.SharerDisk.Children(pdir)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Dir != items[j].Dir {
			return items[i].Dir
		}
		return items[i].Name < items[j].Name
	})
	return s, items, 0, ""
}

// shareSave 处理 /share/sharepage/save（已登录）。
func (f *Fake) shareSave(w http.ResponseWriter, b map[string]any) {
	str := func(k string) string { s, _ := b[k].(string); return s }
	strs := func(k string) []string {
		arr, _ := b[k].([]any)
		var out []string
		for _, x := range arr {
			s, _ := x.(string)
			out = append(out, s)
		}
		return out
	}
	fids, toks := strs("fid_list"), strs("fid_token_list")
	f.mu.Lock()
	f.SaveRequests = append(f.SaveRequests, len(fids))
	if f.Verify {
		f.mu.Unlock()
		reply(w, 41019, "访问异常，请完成安全验证", nil, nil)
		return
	}
	s, _, code, msg := f.shareDir(str("pwd_id"), str("stoken"), "0")
	limit, fail := f.SaveLimit, f.SaveFail
	f.mu.Unlock()
	if code != 0 {
		reply(w, code, msg, nil, nil)
		return
	}
	if len(fids) == 0 || len(fids) != len(toks) || len(fids) > 100 {
		reply(w, 1, "bad fid_list", nil, nil)
		return
	}
	if limit > 0 && len(fids) > limit {
		reply(w, 32003, fmt.Sprintf("非会员单次转存文件数不能超过 %d 个", limit), nil, nil)
		return
	}
	dst, found := f.Disk.Get(str("to_pdir_fid"))
	if !found || !dst.Dir {
		reply(w, 41005, "目标文件夹不存在", nil, nil)
		return
	}
	for i, id := range fids {
		f.mu.Lock()
		in := f.inShare(s, id)
		f.mu.Unlock()
		if !in || toks[i] != "ft-"+id {
			reply(w, 1, "fid_token 校验失败", nil, nil)
			return
		}
		if n, ok := f.SharerDisk.Get(id); !ok || (str("pdir_fid") != "0" && n.Parent != str("pdir_fid")) {
			reply(w, 1, "pdir_fid 不匹配", nil, nil)
			return
		}
	}
	tid := f.newTask("")
	if fail != "" {
		f.mu.Lock()
		f.tasks[tid].saveErr = fail
		f.mu.Unlock()
		ok(w, map[string]any{"task_id": tid})
		return
	}
	var top []string
	for _, id := range fids {
		nid, err := f.copyIn(id, dst.ID)
		if err != nil {
			reply(w, 1, err.Error(), nil, nil)
			return
		}
		top = append(top, nid)
	}
	f.mu.Lock()
	f.tasks[tid].saveTop = top
	f.mu.Unlock()
	ok(w, map[string]any{"task_id": tid})
}

// copyIn 把分享者网盘里的条目整体复制到账号网盘的 parent 下（同名自动改名），返回新 fid。
func (f *Fake) copyIn(id, parent string) (string, error) {
	n, found := f.SharerDisk.Get(id)
	if !found {
		return "", fmt.Errorf("file not exist")
	}
	name := n.Name
	f.mu.Lock()
	if o, ok := f.NameOverride[id]; ok {
		name = o
	}
	f.mu.Unlock()
	if !n.Dir {
		nn, err := f.Disk.CreateFile(parent, name, n.Data, false)
		return nn.ID, err
	}
	d, err := f.Disk.Mkdir(parent, name)
	if err != nil {
		return "", err
	}
	kids, _ := f.SharerDisk.Children(id)
	for _, k := range kids {
		if _, err := f.copyIn(k.ID, d.ID); err != nil {
			return "", err
		}
	}
	return d.ID, nil
}
