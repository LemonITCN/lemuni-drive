package tianyi

// 上传走天翼云盘网页版的分片上传接口（upload.cloud.189.cn/person/*），请求参数按网页版的做法加密与签名：
//   - 随机生成 16 个字符的密钥 l；参数拼成查询串后用 l 做 AES-128-ECB（PKCS#7 填充）加密，十六进制作为 params；
//   - 签名 = HMAC-SHA1(l, "SessionKey=…&Operate=GET&RequestURI=<uri>&Date=<毫秒时间戳>&params=<params>") 的十六进制；
//   - l 用网盘下发的 RSA 公钥（/api/security/generateRsaKey.action）做 PKCS#1 v1.5 加密，Base64 后放 EncryptionText 头；
//   - SessionKey 来自 /v2/getUserBriefInfo.action（网页登录 Cookie 换得）。
// 这些都是网页版前端公开的做法，所有密钥都在运行时向网盘获取，不含任何内置密钥。

import (
	"bytes"
	"context"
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
	"encoding/pem"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// sliceSize 是分片大小（网页版固定 10 MiB；测试里调小）。
var sliceSize int64 = 10 << 20

type rsaPub struct {
	key    *rsa.PublicKey
	pkID   string
	expire time.Time
}

func parsePub(s string) (*rsa.PublicKey, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "-----BEGIN") {
		s = "-----BEGIN PUBLIC KEY-----\n" + s + "\n-----END PUBLIC KEY-----"
	}
	blk, _ := pem.Decode([]byte(s))
	if blk == nil {
		return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的公钥格式不正确", name)
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的公钥格式不正确", name)
	}
	pk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的公钥不是 RSA 公钥", name)
	}
	return pk, nil
}

// uploadSession 返回上传用的 SessionKey 与 RSA 公钥（缓存；force 时重新获取）。
func (c *client) uploadSession(ctx context.Context, force bool) (string, *rsaPub, error) {
	c.upMu.Lock()
	defer c.upMu.Unlock()
	if force {
		c.sessionKey, c.rsaKey = "", nil
	}
	if c.sessionKey == "" {
		var r struct {
			SessionKey string `json:"sessionKey"`
		}
		if err := c.web(ctx, http.MethodGet, "/v2/getUserBriefInfo.action", nil, &r, true); err != nil {
			return "", nil, err
		}
		if r.SessionKey == "" {
			return "", nil, vfs.Errorf("put", "", vfs.ErrAuthExpired, "%s没有返回上传会话，请重新登录", name)
		}
		c.sessionKey = r.SessionKey
	}
	if c.rsaKey == nil || time.Until(c.rsaKey.expire) < time.Minute {
		var r struct {
			PubKey string `json:"pubKey"`
			PkID   string `json:"pkId"`
			Expire int64  `json:"expire"`
		}
		if err := c.web(ctx, http.MethodGet, "/api/security/generateRsaKey.action", nil, &r, true); err != nil {
			return "", nil, err
		}
		k, err := parsePub(r.PubKey)
		if err != nil {
			return "", nil, err
		}
		exp := netdisk.UnixAuto(r.Expire)
		if exp.IsZero() {
			exp = time.Now().Add(5 * time.Minute)
		}
		c.rsaKey = &rsaPub{key: k, pkID: r.PkID, expire: exp}
	}
	return c.sessionKey, c.rsaKey, nil
}

func pkcs7(b []byte, n int) []byte {
	p := n - len(b)%n
	return append(b, bytes.Repeat([]byte{byte(p)}, p)...)
}

// aesECB 用 AES-128-ECB 加密（PKCS#7 填充）。
func aesECB(key, plain []byte) []byte {
	blk, _ := aes.NewCipher(key)
	src := pkcs7(append([]byte(nil), plain...), aes.BlockSize)
	out := make([]byte, len(src))
	for i := 0; i < len(src); i += aes.BlockSize {
		blk.Encrypt(out[i:i+aes.BlockSize], src[i:i+aes.BlockSize])
	}
	return out
}

func randKey() string {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	return string(b)
}

// uploadCall 调用一个加密签名的上传接口，out 接收 data（或整个响应，见调用处）。
func (c *client) uploadCall(ctx context.Context, uri string, params url.Values, out any) error {
	for attempt := 0; ; attempt++ {
		sk, pub, err := c.uploadSession(ctx, attempt > 0)
		if err != nil {
			return err
		}
		l := randKey()
		data := hex.EncodeToString(aesECB([]byte(l[:16]), []byte(params.Encode())))
		date := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha1.New, []byte(l))
		mac.Write([]byte("SessionKey=" + sk + "&Operate=GET&RequestURI=" + uri + "&Date=" + date + "&params=" + data))
		sig := hex.EncodeToString(mac.Sum(nil))
		encKey, err := rsa.EncryptPKCS1v15(rand.Reader, pub.key, []byte(l))
		if err != nil {
			return vfs.Errorf("put", "", vfs.ErrUnavailable, "加密上传密钥失败")
		}
		enc := base64.StdEncoding.EncodeToString(encKey)
		reqID := netdisk.UUID()
		u := c.ep.Upload + uri + "?params=" + data
		resp, err := netdisk.Do(ctx, c.hc, "put", name, true, func() (*http.Request, error) {
			req, err := http.NewRequest(http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Accept", "application/json;charset=UTF-8")
			req.Header.Set("SessionKey", sk)
			req.Header.Set("Signature", sig)
			req.Header.Set("X-Request-Date", date)
			req.Header.Set("X-Request-ID", reqID)
			req.Header.Set("EncryptionText", enc)
			req.Header.Set("PkId", pub.pkID)
			req.Header.Set("User-Agent", webUA)
			req.Header.Set("Referer", c.ep.Web+"/")
			return req, nil
		})
		if err != nil {
			return err
		}
		err = decode(resp, out)
		if err != nil && vfs.KindOf(err) == vfs.ErrAuthExpired && attempt == 0 {
			continue // 上传会话过期：重新获取一次
		}
		return err
	}
}

func (b *backend) Upload(ctx context.Context, u *netdisk.Upload) (netdisk.Item, error) {
	// 逐片算 MD5（大写十六进制），多片时 sliceMd5 = MD5(各片 MD5 用换行连接)。
	var hexes []string
	var raws [][]byte
	for off := int64(0); off < u.Size; off += sliceSize {
		h := md5.New()
		if _, err := io.Copy(h, u.Section(off, min(sliceSize, u.Size-off))); err != nil {
			return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "读取暂存数据失败")
		}
		sum := h.Sum(nil)
		raws = append(raws, sum)
		hexes = append(hexes, strings.ToUpper(hex.EncodeToString(sum)))
	}
	fileMd5 := strings.ToUpper(u.MD5)
	sliceMd5 := fileMd5
	if len(hexes) > 1 {
		s := md5.Sum([]byte(strings.Join(hexes, "\n")))
		sliceMd5 = strings.ToUpper(hex.EncodeToString(s[:]))
	}
	var ir struct {
		Data struct {
			UploadFileID   idStr `json:"uploadFileId"`
			FileDataExists int   `json:"fileDataExists"`
		} `json:"data"`
	}
	p := url.Values{"parentFolderId": {u.ParentID}, "fileName": {u.Name}, "fileSize": {strconv.FormatInt(u.Size, 10)},
		"sliceSize": {strconv.FormatInt(sliceSize, 10)}, "fileMd5": {fileMd5}, "sliceMd5": {sliceMd5}}
	if err := b.c.uploadCall(ctx, "/person/initMultiUpload", p, &ir); err != nil {
		return netdisk.Item{}, err
	}
	upID := string(ir.Data.UploadFileID)
	if upID == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回上传任务", name)
	}
	if ir.Data.FileDataExists != 1 {
		var sent int64
		for i := range raws {
			off := int64(i) * sliceSize
			n := min(sliceSize, u.Size-off)
			if err := b.putSlice(ctx, upID, i+1, raws[i], u, off, n); err != nil {
				return netdisk.Item{}, err
			}
			sent += n
			u.Report(sent)
		}
	} else {
		u.Report(u.Size) // 秒传：网盘里已有相同内容
	}
	var cr struct {
		File struct {
			UserFileID idStr  `json:"userFileId"`
			FileName   string `json:"fileName"`
			FileSize   int64  `json:"fileSize"`
			FileMd5    string `json:"fileMd5"`
		} `json:"file"`
	}
	cp := url.Values{"uploadFileId": {upID}, "fileMd5": {fileMd5}, "sliceMd5": {sliceMd5}, "lazyCheck": {"1"}, "opertype": {"1"}}
	if err := b.c.uploadCall(ctx, "/person/commitMultiUploadFile", cp, &cr); err != nil {
		return netdisk.Item{}, err
	}
	if cr.File.UserFileID == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回新文件 ID", name)
	}
	nm := cr.File.FileName
	if nm == "" {
		nm = u.Name
	}
	return netdisk.Item{ID: string(cr.File.UserFileID), ParentID: u.ParentID, Name: nm, Size: u.Size, ModTime: time.Now(),
		Hashes: map[string]string{vfs.HashMD5: u.MD5}}, nil
}

// putSlice 取分片上传地址并 PUT 数据。
func (b *backend) putSlice(ctx context.Context, upID string, no int, sum []byte, u *netdisk.Upload, off, n int64) error {
	var r struct {
		UploadURLs map[string]struct {
			RequestURL    string `json:"requestURL"`
			RequestHeader string `json:"requestHeader"`
		} `json:"uploadUrls"`
	}
	p := url.Values{"partInfo": {strconv.Itoa(no) + "-" + base64.StdEncoding.EncodeToString(sum)}, "uploadFileId": {upID}}
	if err := b.c.uploadCall(ctx, "/person/getMultiUploadUrls", p, &r); err != nil {
		return err
	}
	x, ok := r.UploadURLs["partNumber_"+strconv.Itoa(no)]
	if !ok || (!strings.HasPrefix(x.RequestURL, "https://") && !strings.HasPrefix(x.RequestURL, "http://")) {
		return vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回分片上传地址", name)
	}
	hdr := http.Header{}
	if raw, err := url.QueryUnescape(x.RequestHeader); err == nil {
		for _, kv := range strings.Split(raw, "&") {
			k, v, ok := strings.Cut(kv, "=")
			if ok && k != "" && !strings.ContainsAny(k, " \r\n:") {
				hdr.Set(k, v)
			}
		}
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, x.RequestURL, u.Section(off, n))
		if err != nil {
			return vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的分片上传地址不正确", name)
		}
		req.ContentLength = n
		for k, vs := range hdr {
			req.Header[k] = vs
		}
		resp, err := b.c.hc.Do(req)
		if err != nil {
			if attempt < 2 && ctx.Err() == nil && netdisk.Backoff(ctx, attempt, 0) == nil {
				continue
			}
			return netdisk.NetErr("put", "", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			return nil
		}
		if attempt < 2 && (resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests) {
			if netdisk.Backoff(ctx, attempt, 0) != nil {
				return netdisk.NetErr("put", "", ctx.Err())
			}
			continue
		}
		var e struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(body, &e)
		return vfs.Errorf("put", "", vfs.ErrUnavailable, "%s上传分片失败（HTTP %d）", name, resp.StatusCode)
	}
}
