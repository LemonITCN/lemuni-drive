package tianyi

// 天翼云盘网页版接口的模拟服务端（HTTPS）：按网页版接口语义（res_code / errorCode、Cookie 登录、fileListAO 分页、
// 批量任务 createBatchTask / checkBatchTask、getFileInfo 下载地址重定向到 CDN、上传接口的 AES + HMAC + RSA 加密签名、
// 统一认证扫码登录）实现，数据放在 fakedisk 里。不含任何真实账号信息。

import (
	"crypto/aes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/fakedisk"
)

type fake struct {
	t    *testing.T
	srv  *httptest.Server
	disk *fakedisk.Disk
	priv *rsa.PrivateKey

	mu       sync.Mutex
	sessions map[string]bool
	tasks    map[string]*ftask
	uploads  map[string]*fup
	shares   []fshare
	qrPolls  int
	slices   int
	sigFails int
	icons    map[string]map[string]string // 文件 ID → 列表里的 icon（测试设置）
}

type ftask struct {
	status int
	polls  int
}

type fup struct {
	parent, name string
	size         int64
	md5, slice   string
	rapid        []byte
	parts        map[int][]byte
	expect       map[int]string
}

type fshare struct {
	id, fileID, code string
	cancelled        bool
}

const testSessionKey = "sess-key-test"

func newFake(t *testing.T) *fake {
	k, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{t: t, disk: fakedisk.New(rootID, 81000000000), priv: k, sessions: map[string]bool{}, tasks: map[string]*ftask{}, uploads: map[string]*fup{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	old := currentEndpoints()
	setEndpoints(endpoints{Web: f.srv.URL + "/c", Upload: f.srv.URL + "/u", Auth: f.srv.URL + "/e"})
	oldSlice := sliceSize
	sliceSize = 1 << 20
	t.Cleanup(func() { setEndpoints(old); sliceSize = oldSlice })
	return f
}

func (f *fake) newSession() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("LOGIN%d%d", len(f.sessions)+1, time.Now().UnixNano())
	f.sessions[id] = true
	return id
}

func (f *fake) cookie() string { return "COOKIE_LOGIN_USER=" + f.newSession() + "; JSESSIONID=abc" }

func (f *fake) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(loginCookie)
	f.mu.Lock()
	defer f.mu.Unlock()
	return err == nil && f.sessions[c.Value]
}

func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json;charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, v map[string]any) {
	v["res_code"] = 0
	v["res_message"] = "成功"
	jsonReply(w, 200, v)
}

func fail(w http.ResponseWriter, code, msg string) {
	jsonReply(w, 400, map[string]any{"res_code": code, "res_message": msg})
}

const ts = "2006-01-02 15:04:05"

func md5Upper(b []byte) string {
	s := md5.Sum(b)
	return strings.ToUpper(hex.EncodeToString(s[:]))
}

func (f *fake) fileJSON(n fakedisk.Node) map[string]any {
	m := map[string]any{"id": n.ID, "name": n.Name, "lastOpTime": n.MTime.In(shanghai).Format(ts), "createDate": n.Created.In(shanghai).Format(ts), "parentId": n.Parent}
	if !n.Dir {
		m["size"] = n.Size()
		m["md5"] = md5Upper(n.Data)
		m["mediaType"] = 0
		f.mu.Lock()
		if ic := f.icons[n.ID]; ic != nil {
			m["icon"] = ic
		}
		f.mu.Unlock()
	}
	return m
}

func (f *fake) listJSON(nodes []fakedisk.Node, page, size int) map[string]any {
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Dir && !nodes[j].Dir })
	pg, _ := fakedisk.Paginate(nodes, (page-1)*size, size)
	files, folders := []map[string]any{}, []map[string]any{}
	for _, n := range pg {
		if n.Dir {
			folders = append(folders, f.fileJSON(n))
		} else {
			files = append(files, f.fileJSON(n))
		}
	}
	return map[string]any{"fileListAO": map[string]any{"count": len(nodes), "fileList": files, "folderList": folders}, "lastRev": 1}
}

func (f *fake) handle(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/e/"):
		f.auth(w, r)
		return
	case strings.HasPrefix(p, "/u/"):
		f.upload(w, r)
		return
	case strings.HasPrefix(p, "/put/"):
		f.putSlice(w, r)
		return
	case strings.HasPrefix(p, "/cdn/"):
		if r.URL.Query().Get("sig") != "ok" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		n, found := f.disk.Get(strings.TrimPrefix(p, "/cdn/"))
		if !found {
			http.NotFound(w, r)
			return
		}
		fakedisk.ServeContent(w, r, n)
		return
	case strings.HasPrefix(p, "/d/"):
		if !f.loggedIn(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		http.Redirect(w, r, f.srv.URL+"/cdn/"+strings.TrimPrefix(p, "/d/")+"?sig=ok", http.StatusFound)
		return
	case p == "/c/api/portal/loginUrl.action":
		http.Redirect(w, r, f.srv.URL+"/e/api/logbox/separate/web/index.html?appId=cloud&lt=LT1&reqId=RQ1", http.StatusFound)
		return
	case p == "/c/api/portal/callbackUnify.action":
		http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: f.newSession(), Path: "/", HttpOnly: true})
		http.Redirect(w, r, f.srv.URL+"/c/web/main/", http.StatusFound)
		return
	case p == "/c/web/main/":
		_, _ = w.Write([]byte("<html>main</html>"))
		return
	}
	if r.Header.Get("Accept") != "application/json;charset=UTF-8" {
		fail(w, "BadAccept", "缺少 Accept 头")
		return
	}
	if !f.loggedIn(r) {
		jsonReply(w, 400, map[string]any{"errorCode": "InvalidSessionKey", "errorMsg": "会话已失效"})
		return
	}
	_ = r.ParseForm()
	v := r.Form.Get
	if r.Method == http.MethodGet && v("noCache") == "" {
		fail(w, "BadRequest", "缺少 noCache")
		return
	}
	switch strings.TrimPrefix(p, "/c") {
	case "/api/open/file/listFiles.action":
		kids, err := f.disk.Children(v("folderId"))
		if err != nil {
			fail(w, "FileNotFound", "文件夹不存在")
			return
		}
		page, _ := strconv.Atoi(v("pageNum"))
		size, _ := strconv.Atoi(v("pageSize"))
		if page < 1 || size < 1 {
			fail(w, "BadRequest", "分页参数错误")
			return
		}
		ok(w, f.listJSON(kids, page, size))
	case "/api/open/file/searchFiles.action":
		page, _ := strconv.Atoi(v("pageNum"))
		size, _ := strconv.Atoi(v("pageSize"))
		ok(w, f.listJSON(f.disk.Search(v("folderId"), v("filename")), page, size))
	case "/api/open/file/createFolder.action":
		if _, exists := f.disk.Child(v("parentFolderId"), v("folderName")); exists {
			fail(w, "FileAlreadyExists", "文件夹已存在")
			return
		}
		n, err := f.disk.Mkdir(v("parentFolderId"), v("folderName"))
		if err != nil {
			fail(w, "FileNotFound", "父文件夹不存在")
			return
		}
		ok(w, map[string]any{"id": n.ID, "name": n.Name, "parentId": n.Parent, "createDate": n.Created.In(shanghai).Format(ts)})
	case "/api/open/file/renameFile.action", "/api/open/file/renameFolder.action":
		id, nm := v("fileId"), v("destFileName")
		if strings.HasSuffix(p, "renameFolder.action") {
			id, nm = v("folderId"), v("destFolderName")
		}
		n, found := f.disk.Get(id)
		if !found || n.Dir != strings.HasSuffix(p, "renameFolder.action") {
			fail(w, "FileNotFound", "文件不存在")
			return
		}
		if err := f.disk.Rename(id, nm); err != nil {
			fail(w, "FileAlreadyExists", "同名文件已存在")
			return
		}
		ok(w, map[string]any{})
	case "/api/open/batch/createBatchTask.action":
		f.batch(w, v("type"), v("taskInfos"), v("targetFolderId"))
	case "/api/open/batch/checkBatchTask.action":
		f.mu.Lock()
		tk := f.tasks[v("taskId")]
		st := 3
		if tk != nil {
			tk.polls++
			if tk.polls > 1 {
				st = tk.status
			}
		}
		f.mu.Unlock()
		if tk == nil {
			fail(w, "TaskNotFound", "任务不存在")
			return
		}
		ok(w, map[string]any{"taskId": v("taskId"), "taskStatus": st, "failedCount": 0, "successedCount": 1})
	case "/api/portal/getFileInfo.action":
		n, found := f.disk.Get(v("fileId"))
		if !found || n.Dir {
			fail(w, "FileNotFound", "文件不存在")
			return
		}
		ok(w, map[string]any{"fileId": n.ID, "fileName": n.Name, "fileDownloadUrl": strings.TrimPrefix(f.srv.URL, "https:") + "/d/" + n.ID})
	case "/api/portal/getUserSizeInfo.action":
		ok(w, map[string]any{"cloudCapacityInfo": map[string]any{"totalSize": int64(2 << 40), "usedSize": f.disk.Used(), "freeSize": int64(2<<40) - f.disk.Used()},
			"familyCapacityInfo": map[string]any{"totalSize": 0}})
	case "/v2/getUserBriefInfo.action":
		ok(w, map[string]any{"sessionKey": testSessionKey, "userAccount": "189****0000@189.cn", "nickname": "测试"})
	case "/api/security/generateRsaKey.action":
		der, _ := x509.MarshalPKIXPublicKey(&f.priv.PublicKey)
		ok(w, map[string]any{"pubKey": base64.StdEncoding.EncodeToString(der), "pkId": "PK1", "expire": time.Now().Add(10 * time.Minute).UnixMilli()})
	case "/api/open/share/createShareLink.action":
		f.mu.Lock()
		id := strconv.Itoa(9000 + len(f.shares))
		f.shares = append(f.shares, fshare{id: id, fileID: v("fileId"), code: "ab12"})
		f.mu.Unlock()
		ok(w, map[string]any{"shareLinkList": []map[string]any{{"shareId": id, "url": "https://cloud.189.cn/t/" + id, "accessCode": "ab12"}}})
	case "/api/portal/listShares.action":
		f.mu.Lock()
		list := []map[string]any{}
		for _, s := range f.shares {
			if !s.cancelled {
				list = append(list, map[string]any{"shareId": s.id, "accessURL": "https://cloud.189.cn/t/" + s.id, "accessCode": s.code, "fileId": s.fileID,
					"shareTime": time.Now().UnixMilli(), "expireTime": int64(4102444800000)})
			}
		}
		f.mu.Unlock()
		ok(w, map[string]any{"data": list, "recordCount": len(list)})
	case "/api/portal/cancelShare.action":
		f.mu.Lock()
		for i := range f.shares {
			if f.shares[i].id == v("shareIdList") && v("cancelType") == "1" {
				f.shares[i].cancelled = true
			}
		}
		f.mu.Unlock()
		ok(w, map[string]any{})
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) batch(w http.ResponseWriter, typ, infos, target string) {
	var list []struct {
		FileID   string `json:"fileId"`
		FileName string `json:"fileName"`
		IsFolder int    `json:"isFolder"`
	}
	if json.Unmarshal([]byte(infos), &list) != nil || len(list) == 0 {
		fail(w, "BadRequest", "taskInfos 格式错误")
		return
	}
	status := 4
	for _, it := range list {
		var err error
		switch typ {
		case "MOVE":
			err = f.disk.Move(it.FileID, target)
		case "COPY":
			_, err = f.disk.Copy(it.FileID, target)
		case "DELETE":
			err = f.disk.Trash(it.FileID)
		case "RESTORE":
			err = f.disk.Restore(it.FileID)
		case "CLEAR_RECYCLE":
			err = f.disk.Purge(it.FileID)
		default:
			fail(w, "BadRequest", "未知任务类型")
			return
		}
		if err == fakedisk.ErrExists {
			status = 2
		} else if err != nil {
			fail(w, "FileNotFound", "文件不存在")
			return
		}
	}
	f.mu.Lock()
	id := strconv.Itoa(len(f.tasks) + 1)
	f.tasks[id] = &ftask{status: status}
	f.mu.Unlock()
	ok(w, map[string]any{"taskId": id})
}

// decrypt 校验上传接口的加密与签名，返回解密后的参数。
func (f *fake) decrypt(r *http.Request) (url.Values, bool) {
	enc, err := base64.StdEncoding.DecodeString(r.Header.Get("EncryptionText"))
	if err != nil || r.Header.Get("PkId") != "PK1" || r.Header.Get("SessionKey") != testSessionKey || r.Header.Get("X-Request-ID") == "" {
		return nil, false
	}
	l, err := rsa.DecryptPKCS1v15(rand.Reader, f.priv, enc)
	if err != nil || len(l) < 16 {
		return nil, false
	}
	data := r.URL.Query().Get("params")
	mac := hmac.New(sha1.New, l)
	mac.Write([]byte("SessionKey=" + testSessionKey + "&Operate=GET&RequestURI=" + strings.TrimPrefix(r.URL.Path, "/u") + "&Date=" + r.Header.Get("X-Request-Date") + "&params=" + data))
	if hex.EncodeToString(mac.Sum(nil)) != r.Header.Get("Signature") {
		return nil, false
	}
	ct, err := hex.DecodeString(data)
	if err != nil || len(ct)%16 != 0 || len(ct) == 0 {
		return nil, false
	}
	blk, _ := aes.NewCipher(l[:16])
	pt := make([]byte, len(ct))
	for i := 0; i < len(ct); i += 16 {
		blk.Decrypt(pt[i:i+16], ct[i:i+16])
	}
	pad := int(pt[len(pt)-1])
	if pad < 1 || pad > 16 {
		return nil, false
	}
	q, err := url.ParseQuery(string(pt[:len(pt)-pad]))
	return q, err == nil
}

func (f *fake) upload(w http.ResponseWriter, r *http.Request) {
	q, valid := f.decrypt(r)
	if !valid {
		f.mu.Lock()
		f.sigFails++
		f.mu.Unlock()
		jsonReply(w, 400, map[string]any{"code": "InvalidSignature", "msg": "签名错误"})
		return
	}
	switch strings.TrimPrefix(r.URL.Path, "/u") {
	case "/person/initMultiUpload":
		size, _ := strconv.ParseInt(q.Get("fileSize"), 10, 64)
		if p, found := f.disk.Get(q.Get("parentFolderId")); !found || !p.Dir {
			jsonReply(w, 400, map[string]any{"code": "ParentFolderNotFound", "msg": "目录不存在"})
			return
		}
		u := &fup{parent: q.Get("parentFolderId"), name: q.Get("fileName"), size: size, md5: q.Get("fileMd5"), slice: q.Get("sliceMd5"),
			parts: map[int][]byte{}, expect: map[int]string{}}
		exists := 0
		for _, n := range f.disk.Search(rootID, "") {
			if !n.Dir && n.Size() == size && md5Upper(n.Data) == u.md5 {
				u.rapid = n.Data
				exists = 1
			}
		}
		f.mu.Lock()
		id := strconv.FormatInt(700+f.disk.Seq(), 10)
		f.uploads[id] = u
		f.mu.Unlock()
		jsonReply(w, 200, map[string]any{"code": "SUCCESS", "data": map[string]any{"uploadType": 1, "uploadHost": "upload.cloud.189.cn", "uploadFileId": id, "fileDataExists": exists}})
	case "/person/getMultiUploadUrls":
		n, b64, _ := strings.Cut(q.Get("partInfo"), "-")
		f.mu.Lock()
		u := f.uploads[q.Get("uploadFileId")]
		if u != nil {
			no, _ := strconv.Atoi(n)
			u.expect[no] = b64
		}
		f.mu.Unlock()
		if u == nil {
			jsonReply(w, 400, map[string]any{"code": "UploadFileNotFound", "msg": "上传任务不存在"})
			return
		}
		hdr := url.QueryEscape("Content-Type=application/octet-stream&x-amz-meta-md5=" + b64 + "&Authorization=AWS fake")
		jsonReply(w, 200, map[string]any{"code": "SUCCESS", "uploadUrls": map[string]any{"partNumber_" + n: map[string]any{
			"requestURL": f.srv.URL + "/put/" + q.Get("uploadFileId") + "/" + n + "?X-Amz-Signature=x", "requestHeader": hdr}}})
	case "/person/commitMultiUploadFile":
		f.mu.Lock()
		u := f.uploads[q.Get("uploadFileId")]
		f.mu.Unlock()
		if u == nil || q.Get("lazyCheck") != "1" || q.Get("opertype") == "" {
			jsonReply(w, 400, map[string]any{"code": "UploadFileNotFound", "msg": "上传任务不存在"})
			return
		}
		data := u.rapid
		if data == nil {
			var hexes []string
			for i := 1; i <= len(u.parts); i++ {
				data = append(data, u.parts[i]...)
				hexes = append(hexes, md5Upper(u.parts[i]))
			}
			want := u.md5
			if len(hexes) > 1 {
				want = md5Upper([]byte(strings.Join(hexes, "\n")))
			}
			if want != u.slice || q.Get("sliceMd5") != u.slice {
				jsonReply(w, 400, map[string]any{"code": "SliceMd5Error", "msg": "分片校验失败"})
				return
			}
		}
		if int64(len(data)) != u.size || md5Upper(data) != u.md5 || q.Get("fileMd5") != u.md5 {
			jsonReply(w, 400, map[string]any{"code": "FileMd5Error", "msg": "文件校验失败"})
			return
		}
		n, err := f.disk.CreateFile(u.parent, u.name, data, false)
		if err != nil {
			jsonReply(w, 400, map[string]any{"code": "FileAlreadyExists", "msg": "同名文件已存在"})
			return
		}
		f.mu.Lock()
		delete(f.uploads, q.Get("uploadFileId"))
		f.mu.Unlock()
		jsonReply(w, 200, map[string]any{"code": "SUCCESS", "file": map[string]any{"userFileId": n.ID, "fileName": n.Name, "fileSize": n.Size(), "fileMd5": u.md5}})
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) putSlice(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/put/"), "/")
	if len(parts) != 2 || r.Method != http.MethodPut || r.Header.Get("Authorization") != "AWS fake" {
		http.Error(w, "bad", http.StatusForbidden)
		return
	}
	no, _ := strconv.Atoi(parts[1])
	data, _ := io.ReadAll(r.Body)
	s := md5.Sum(data)
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.uploads[parts[0]]
	if u == nil || u.expect[no] != base64.StdEncoding.EncodeToString(s[:]) || r.Header.Get("x-amz-meta-md5") != u.expect[no] {
		http.Error(w, "BadDigest", http.StatusBadRequest)
		return
	}
	u.parts[no] = data
	f.slices++
	w.WriteHeader(http.StatusOK)
}

// auth 模拟统一认证的扫码登录。
func (f *fake) auth(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	v := r.Form.Get
	switch strings.TrimPrefix(r.URL.Path, "/e") {
	case "/api/logbox/separate/web/index.html":
		http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "authsess", Path: "/"})
		_, _ = w.Write([]byte("<html>login</html>"))
	case "/api/logbox/oauth2/appConf.do":
		if r.Header.Get("lt") != "LT1" || r.Header.Get("reqId") != "RQ1" || v("appKey") != "cloud" {
			jsonReply(w, 200, map[string]any{"result": "-1", "msg": "参数错误"})
			return
		}
		jsonReply(w, 200, map[string]any{"result": "0", "data": map[string]any{"returnUrl": f.srv.URL + "/c/api/portal/callbackUnify.action", "paramId": "PARAM1"}})
	case "/api/logbox/oauth2/getUUID.do":
		if c, err := r.Cookie("JSESSIONID"); err != nil || c.Value != "authsess" {
			jsonReply(w, 200, map[string]any{"result": "-1"})
			return
		}
		jsonReply(w, 200, map[string]any{"uuid": "qruuid-1", "encryuuid": "encry-1", "encodeuuid": "encode-1"})
	case "/api/logbox/oauth2/image.do":
		if v("uuid") != "encode-1" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...))
	case "/api/logbox/oauth2/qrcodeLoginState.do":
		if v("uuid") != "qruuid-1" || v("encryuuid") != "encry-1" || v("paramId") != "PARAM1" || r.Header.Get("lt") != "LT1" {
			jsonReply(w, 200, map[string]any{"status": -1, "msg": "参数错误"})
			return
		}
		f.mu.Lock()
		f.qrPolls++
		n := f.qrPolls
		f.mu.Unlock()
		switch n {
		case 1:
			jsonReply(w, 200, map[string]any{"status": -106, "msg": "等待扫码"})
		case 2:
			jsonReply(w, 200, map[string]any{"status": -11002, "msg": "已扫码"})
		default:
			jsonReply(w, 200, map[string]any{"status": 0, "msg": "登录成功", "redirectUrl": f.srv.URL + "/c/api/portal/callbackUnify.action?redirectURL=main"})
		}
	default:
		http.NotFound(w, r)
	}
}
