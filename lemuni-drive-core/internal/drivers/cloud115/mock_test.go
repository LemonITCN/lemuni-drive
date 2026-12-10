package cloud115

// 115 开放平台的模拟服务端：按开放平台接口语义（{state, code, message, data}、Bearer 令牌、refresh_token 轮换、
// 不存在的目录回退到根目录列表、上传 init 的秒传与二次校验、OSS STS 分片上传与回调）实现，数据放在 fakedisk 里。
// 不含任何真实账号信息。

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/fakedisk"
)

const (
	testAppID     = "100195123"
	testAK        = "STS.testak"
	testSK        = "test-secret"
	testSTSToken  = "sts-token"
	testBucket    = "fhnfile"
	testUserAgent = downloadUA
)

type fake struct {
	t    *testing.T
	srv  *httptest.Server
	disk *fakedisk.Disk

	mu        sync.Mutex
	access    map[string]bool
	refresh   map[string]bool
	tokenN    int
	challenge map[string]string // uid → code_challenge
	polls     int
	uploads   map[string]*fupload // object → 上传
	multipart map[string]map[int][]byte
	parts     int
	refreshes int
	// thumbs 是文件 ID → 列表里的 thumb；play 模拟 /open/video/play（nil 时报不支持）
	thumbs map[string]string
	play   func(pc string) (ok bool, code int, msg string, data any)
}

type fupload struct {
	parent, name string
	size         int64
	sha1         string
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, disk: fakedisk.New("0", 3000000000), access: map[string]bool{}, refresh: map[string]bool{}, challenge: map[string]string{},
		uploads: map[string]*fupload{}, multipart: map[string]map[int][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	old := currentEndpoints()
	setEndpoints(endpoints{API: f.srv.URL + "/pro", Passport: f.srv.URL + "/passport", QRCode: f.srv.URL + "/qr",
		OSS: func(endpoint, bucket string) string { return f.srv.URL + "/oss/" + bucket }})
	oldPart := partSize
	partSize = 1 << 20
	t.Cleanup(func() { setEndpoints(old); partSize = oldPart })
	return f
}

// issue 签发一对令牌。
func (f *fake) issue() (string, string) {
	f.tokenN++
	a := fmt.Sprintf("at-%d-abcdefghijklmnopqrstuvwxyz", f.tokenN)
	r := fmt.Sprintf("rt-%d-abcdefghijklmnopqrstuvwxyz", f.tokenN)
	f.access[a] = true
	f.refresh[r] = true
	return a, r
}

func (f *fake) expireAccess() {
	f.mu.Lock()
	f.access = map[string]bool{}
	f.mu.Unlock()
}

func reply(w http.ResponseWriter, ok bool, code int, msg string, data any, extra map[string]any) {
	m := map[string]any{"state": ok, "code": code, "message": msg, "data": data}
	for k, v := range extra {
		m[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(m)
}

func okData(w http.ResponseWriter, data any) { reply(w, true, 0, "", data, nil) }

func fail(w http.ResponseWriter, code int, msg string) { reply(w, false, code, msg, nil, nil) }

func sha1Upper(b []byte) string {
	s := sha1.Sum(b)
	return strings.ToUpper(hex.EncodeToString(s[:]))
}

func pickCode(id string) string { return "pc" + id }

func idFromPick(pc string) string { return strings.TrimPrefix(pc, "pc") }

func (f *fake) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/passport/"):
		f.passport(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/qr/"):
		f.mu.Lock()
		f.polls++
		n := f.polls
		f.mu.Unlock()
		st := []int{0, 1, 2}[min(n-1, 2)]
		_ = json.NewEncoder(w).Encode(map[string]any{"state": 1, "code": 0, "data": map[string]any{"status": st, "msg": "", "version": "1"}})
		return
	case strings.HasPrefix(r.URL.Path, "/oss/"):
		f.oss(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/dl/"):
		if r.Header.Get("User-Agent") != testUserAgent {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		n, found := f.disk.Get(strings.TrimPrefix(r.URL.Path, "/dl/"))
		if !found || n.Dir {
			http.NotFound(w, r)
			return
		}
		fakedisk.ServeContent(w, r, n)
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	valid := f.access[tok]
	f.mu.Unlock()
	if !valid {
		fail(w, 40140125, "access_token 校验失败（已过期或无效）")
		return
	}
	_ = r.ParseForm()
	v := r.Form.Get
	switch strings.TrimPrefix(r.URL.Path, "/pro") {
	case "/open/user/info":
		okData(w, map[string]any{"user_id": 30000001, "user_name": "测试用户",
			"rt_space_info": map[string]any{"all_total": map[string]any{"size": int64(5 << 40)}, "all_remain": map[string]any{"size": int64(5<<40) - f.disk.Used()},
				"all_use": map[string]any{"size": f.disk.Used()}}})
	case "/open/ufile/files":
		cid := v("cid")
		kids, err := f.disk.Children(cid)
		if err != nil {
			cid = "0" // 115 对不存在的目录回退到根目录
			kids, _ = f.disk.Children("0")
		}
		off, _ := strconv.Atoi(v("offset"))
		limit, _ := strconv.Atoi(v("limit"))
		if limit <= 0 || limit > 1150 || v("cur") != "1" || v("show_dir") != "1" {
			fail(w, 1, "参数错误")
			return
		}
		sort.SliceStable(kids, func(i, j int) bool { return kids[i].Dir && !kids[j].Dir })
		page, _ := fakedisk.Paginate(kids, off, limit)
		list := []map[string]any{}
		for _, n := range page {
			list = append(list, f.itemJSON(n))
		}
		reply(w, true, 0, "", list, map[string]any{"count": len(kids), "cid": cid, "offset": off, "limit": limit})
	case "/open/folder/get_info":
		n, found := f.disk.Get(v("file_id"))
		if !found || n.ID == "0" {
			fail(w, 1, "文件不存在或已删除")
			return
		}
		var paths []map[string]any
		for cur := n.Parent; ; {
			p, _ := f.disk.Get(cur)
			paths = append([]map[string]any{{"file_id": cur, "file_name": p.Name}}, paths...)
			if cur == "0" {
				break
			}
			cur = p.Parent
		}
		cat := "1"
		if n.Dir {
			cat = "0"
		}
		okData(w, map[string]any{"file_id": n.ID, "file_name": n.Name, "file_category": cat, "size_byte": n.Size(), "sha1": sha1Upper(n.Data),
			"pick_code": pickCode(n.ID), "utime": n.MTime.Unix(), "ptime": n.Created.Unix(), "paths": paths})
	case "/open/folder/add":
		if _, exists := f.disk.Child(v("pid"), v("file_name")); exists {
			fail(w, 20004, "该目录名称已存在。")
			return
		}
		n, err := f.disk.Mkdir(v("pid"), v("file_name"))
		if err != nil {
			fail(w, 1, "父目录不存在")
			return
		}
		okData(w, map[string]any{"file_name": n.Name, "file_id": n.ID})
	case "/open/ufile/update":
		if err := f.disk.Rename(v("file_id"), v("file_name")); err != nil {
			f.diskErr(w, err)
			return
		}
		okData(w, map[string]any{"file_name": v("file_name")})
	case "/open/ufile/move":
		for _, id := range strings.Split(v("file_ids"), ",") {
			if err := f.disk.Move(id, v("to_cid")); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		okData(w, []any{})
	case "/open/ufile/copy":
		if v("nodupli") != "1" {
			fail(w, 1, "参数错误")
			return
		}
		for _, id := range strings.Split(v("file_id"), ",") {
			if _, err := f.disk.Copy(id, v("pid")); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		okData(w, []any{})
	case "/open/ufile/delete":
		for _, id := range strings.Split(v("file_ids"), ",") {
			if err := f.disk.Trash(id); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		okData(w, []any{})
	case "/open/video/play":
		f.mu.Lock()
		play := f.play
		f.mu.Unlock()
		if play == nil || r.Method != http.MethodGet {
			fail(w, 1, "不支持")
			return
		}
		ok, code, msg, data := play(v("pick_code"))
		reply(w, ok, code, msg, data, nil)
	case "/open/ufile/downurl":
		if r.Method != http.MethodPost || r.Header.Get("User-Agent") != testUserAgent {
			fail(w, 1, "参数错误")
			return
		}
		n, found := f.disk.Get(idFromPick(v("pick_code")))
		if !found || n.Dir {
			fail(w, 1, "文件不存在")
			return
		}
		okData(w, map[string]any{n.ID: map[string]any{"file_name": n.Name, "file_size": n.Size(), "pick_code": pickCode(n.ID), "sha1": sha1Upper(n.Data),
			"url": map[string]any{"url": f.srv.URL + "/dl/" + n.ID + "?t=1"}}})
	case "/open/upload/init":
		f.initUpload(w, v)
	case "/open/upload/get_token":
		okData(w, map[string]any{"endpoint": "http://oss-cn-shenzhen.aliyuncs.com", "AccessKeyId": testAK, "AccessKeySecret": testSK,
			"SecurityToken": testSTSToken, "Expiration": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	case "/open/ufile/search":
		var list []map[string]any
		for _, n := range f.disk.Search(v("cid"), v("search_value")) {
			cat := "1"
			if n.Dir {
				cat = "0"
			}
			list = append(list, map[string]any{"file_id": n.ID, "file_name": n.Name, "file_size": strconv.FormatInt(n.Size(), 10), "parent_id": n.Parent,
				"file_category": cat, "sha1": sha1Upper(n.Data), "pick_code": pickCode(n.ID), "user_utime": strconv.FormatInt(n.MTime.Unix(), 10)})
		}
		off, _ := strconv.Atoi(v("offset"))
		limit, _ := strconv.Atoi(v("limit"))
		page, _ := fakedisk.Paginate(list, off, limit)
		reply(w, true, 0, "", page, map[string]any{"count": len(list), "offset": off, "limit": limit})
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) itemJSON(n fakedisk.Node) map[string]any {
	fc := "1"
	if n.Dir {
		fc = "0"
	}
	m := map[string]any{"fid": n.ID, "pid": n.Parent, "fc": fc, "fn": n.Name, "fs": n.Size(), "pc": pickCode(n.ID),
		"sha1": sha1Upper(n.Data), "upt": n.MTime.Unix(), "uet": n.MTime.Unix(), "ico": "txt"}
	f.mu.Lock()
	if th := f.thumbs[n.ID]; th != "" {
		m["thumb"] = th
	}
	f.mu.Unlock()
	if strings.HasSuffix(n.Name, ".mkv") {
		m["isv"] = 1
	}
	return m
}

func (f *fake) diskErr(w http.ResponseWriter, err error) {
	switch err {
	case fakedisk.ErrExists:
		fail(w, 20004, "目标目录存在同名文件")
	case fakedisk.ErrNotFound:
		fail(w, 1, "文件不存在或已删除")
	default:
		fail(w, 1, err.Error())
	}
}

func (f *fake) passport(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	v := r.Form.Get
	f.mu.Lock()
	defer f.mu.Unlock()
	switch strings.TrimPrefix(r.URL.Path, "/passport") {
	case "/open/authDeviceCode":
		if v("client_id") != testAppID || v("code_challenge_method") != "sha256" || v("code_challenge") == "" {
			fail(w, 40198002, "应用不存在")
			return
		}
		uid := fmt.Sprintf("uid%d", len(f.challenge)+1)
		f.challenge[uid] = v("code_challenge")
		okData(w, map[string]any{"uid": uid, "time": time.Now().Unix(), "qrcode": "https://115.com/scan/dg-" + uid, "sign": "sign-" + uid})
	case "/open/deviceCodeToToken":
		sum := sha256.Sum256([]byte(v("code_verifier")))
		if f.challenge[v("uid")] == "" || base64.StdEncoding.EncodeToString(sum[:]) != f.challenge[v("uid")] {
			fail(w, 40140110, "code_verifier 校验失败")
			return
		}
		a, rt := f.issue()
		okData(w, map[string]any{"access_token": a, "refresh_token": rt, "expires_in": 7200})
	case "/open/refreshToken":
		rt := v("refresh_token")
		if !f.refresh[rt] {
			fail(w, 40140116, "refresh_token 无效")
			return
		}
		delete(f.refresh, rt) // 115 的规则：续期后旧的 refresh_token 失效
		f.refreshes++
		a, nrt := f.issue()
		okData(w, map[string]any{"access_token": a, "refresh_token": nrt, "expires_in": 7200})
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) initUpload(w http.ResponseWriter, v func(string) string) {
	target := v("target")
	if !strings.HasPrefix(target, "U_1_") {
		fail(w, 1, "target 参数错误")
		return
	}
	parent := strings.TrimPrefix(target, "U_1_")
	if p, found := f.disk.Get(parent); !found || !p.Dir {
		fail(w, 1, "目录不存在")
		return
	}
	size, _ := strconv.ParseInt(v("file_size"), 10, 64)
	fileid := v("fileid")
	if len(fileid) != 40 || fileid != strings.ToUpper(fileid) || len(v("preid")) != 40 {
		fail(w, 1, "fileid 参数错误")
		return
	}
	// 秒传：已有相同内容时要求二次校验
	for _, n := range f.disk.Search("0", "") {
		if n.Dir || n.Size() != size || sha1Upper(n.Data) != fileid || size == 0 {
			continue
		}
		end := min(size-1, 99)
		if v("sign_key") == "" {
			okData(w, map[string]any{"status": 7, "sign_key": "sk1", "sign_check": fmt.Sprintf("0-%d", end)})
			return
		}
		if v("sign_val") != sha1Upper(n.Data[:end+1]) {
			fail(w, 1, "校验失败")
			return
		}
		nn, err := f.disk.CreateFile(parent, v("file_name"), n.Data, false)
		if err != nil {
			f.diskErr(w, err)
			return
		}
		okData(w, map[string]any{"status": 2, "file_id": nn.ID, "pick_code": pickCode(nn.ID)})
		return
	}
	f.mu.Lock()
	obj := fmt.Sprintf("tmp/%d/%s", f.disk.Seq(), sha1Upper([]byte(v("file_name")))[:8])
	f.uploads[obj] = &fupload{parent: parent, name: v("file_name"), size: size, sha1: fileid}
	f.mu.Unlock()
	cb := `{"callbackUrl":"https://uplb.115.com/3.0/callback.php","callbackBody":"bucket=${bucket}&object=${object}&etag=${etag}&size=${size}"}`
	okData(w, map[string]any{"status": 1, "bucket": testBucket, "object": obj, "target": target,
		"callback": map[string]any{"callback": cb, "callback_var": `{"x:scene":"0"}`}})
}

// ossSign 独立按 OSS V1 规则重算签名。
func ossSign(r *http.Request, bucket, object string) string {
	var keys []string
	for k := range r.Header {
		if lk := strings.ToLower(k); strings.HasPrefix(lk, "x-oss-") {
			keys = append(keys, lk)
		}
	}
	sort.Strings(keys)
	s := r.Method + "\n" + r.Header.Get("Content-MD5") + "\n" + r.Header.Get("Content-Type") + "\n" + r.Header.Get("Date") + "\n"
	for _, k := range keys {
		s += k + ":" + r.Header.Get(k) + "\n"
	}
	s += "/" + bucket + "/" + object
	q := r.URL.Query()
	var sub []string
	for _, k := range []string{"partNumber", "uploadId", "uploads"} {
		if _, ok := q[k]; ok {
			if q.Get(k) != "" {
				sub = append(sub, k+"="+q.Get(k))
			} else {
				sub = append(sub, k)
			}
		}
	}
	sort.Strings(sub)
	if len(sub) > 0 {
		s += "?" + strings.Join(sub, "&")
	}
	m := hmac.New(sha1.New, []byte(testSK))
	m.Write([]byte(s))
	return "OSS " + testAK + ":" + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func (f *fake) oss(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/oss/")
	bucket, object, _ := strings.Cut(rest, "/")
	if bucket != testBucket || r.Header.Get("x-oss-security-token") != testSTSToken || r.Header.Get("Authorization") != ossSign(r, bucket, object) {
		http.Error(w, "<Error><Code>SignatureDoesNotMatch</Code></Error>", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	up := f.uploads[object]
	f.mu.Unlock()
	if up == nil {
		http.Error(w, "NoSuchKey", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		f.mu.Lock()
		id := fmt.Sprintf("UPID%d", f.disk.Seq())
		f.multipart[id] = map[int][]byte{}
		f.mu.Unlock()
		fmt.Fprintf(w, "<InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>", bucket, object, id)
	case r.Method == http.MethodPut && q.Get("uploadId") != "":
		n, _ := strconv.Atoi(q.Get("partNumber"))
		data, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		parts := f.multipart[q.Get("uploadId")]
		if parts == nil {
			f.mu.Unlock()
			http.Error(w, "NoSuchUpload", http.StatusNotFound)
			return
		}
		parts[n] = data
		f.parts++
		f.mu.Unlock()
		w.Header().Set("ETag", `"`+strings.ToUpper(sha1Upper(data)[:32])+`"`)
	case r.Method == http.MethodPost && q.Get("uploadId") != "":
		if r.Header.Get("x-oss-callback") == "" {
			http.Error(w, "missing callback", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var x struct {
			Parts []struct {
				N    int    `xml:"PartNumber"`
				ETag string `xml:"ETag"`
			} `xml:"Part"`
		}
		if xml.Unmarshal(body, &x) != nil {
			http.Error(w, "MalformedXML", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		parts := f.multipart[q.Get("uploadId")]
		var all []byte
		for i, p := range x.Parts {
			d, ok := parts[p.N]
			if !ok || p.N != i+1 || p.ETag != `"`+strings.ToUpper(sha1Upper(d)[:32])+`"` {
				f.mu.Unlock()
				http.Error(w, "InvalidPart", http.StatusBadRequest)
				return
			}
			all = append(all, d...)
		}
		delete(f.multipart, q.Get("uploadId"))
		f.mu.Unlock()
		if int64(len(all)) != up.size || sha1Upper(all) != up.sha1 {
			w.WriteHeader(203)
			_, _ = w.Write([]byte(`{"state":false,"code":1,"message":"校验失败"}`))
			return
		}
		n, err := f.disk.CreateFile(up.parent, up.name, all, false)
		if err != nil {
			w.WriteHeader(203)
			_, _ = w.Write([]byte(`{"state":false,"code":1,"message":"创建失败"}`))
			return
		}
		f.mu.Lock()
		delete(f.uploads, object)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"state": true, "code": 0, "message": "", "data": map[string]any{"file_id": n.ID,
			"pick_code": pickCode(n.ID), "file_name": n.Name, "file_size": n.Size(), "sha1": up.sha1}})
	case r.Method == http.MethodDelete:
		f.mu.Lock()
		delete(f.multipart, q.Get("uploadId"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}
