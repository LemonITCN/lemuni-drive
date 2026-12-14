package cos

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Encode 按 COS 签名规则做 URL 编码：除 A-Z a-z 0-9 - _ . ~ 以外全部 %XX（大写十六进制）。
func Encode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
	}
	return b.String()
}

// canonical 把键值对按 COS 规则排成「键列表」与「键=值&…」。
func canonical(kv map[string]string) (list, joined string) {
	type pair struct{ k, v string }
	ps := make([]pair, 0, len(kv))
	for k, v := range kv {
		ps = append(ps, pair{strings.ToLower(Encode(k)), Encode(v)})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].k < ps[j].k })
	keys, items := make([]string, len(ps)), make([]string, len(ps))
	for i, p := range ps {
		keys[i], items[i] = p.k, p.k+"="+p.v
	}
	return strings.Join(keys, ";"), strings.Join(items, "&")
}

func hmacSHA1Hex(key, data string) string {
	m := hmac.New(sha1.New, []byte(key))
	m.Write([]byte(data))
	return hex.EncodeToString(m.Sum(nil))
}

// signParts 计算 COS 原生签名的各个字段（腾讯云文档「请求签名」436/7778）：
// SignKey = HMAC-SHA1(SecretKey, KeyTime)，HttpString = 小写方法\n路径\n参数\n头部\n，
// StringToSign = sha1\nKeyTime\nSHA1(HttpString)\n，Signature = HMAC-SHA1(SignKey 的十六进制串, StringToSign)。
// path 是未编码的请求路径（/ 开头，例如 /照片/a.jpg）。
func signParts(secretKey, method, path string, query url.Values, headers map[string]string, start time.Time, ttl time.Duration) (keyTime, headerList, paramList, sig string) {
	keyTime = strconv.FormatInt(start.Unix(), 10) + ";" + strconv.FormatInt(start.Add(ttl).Unix(), 10)
	qm := map[string]string{}
	for k, vs := range query {
		v := ""
		if len(vs) > 0 {
			v = vs[0]
		}
		qm[k] = v
	}
	paramList, params := canonical(qm)
	headerList, hdrs := canonical(headers)
	httpString := strings.ToLower(method) + "\n" + path + "\n" + params + "\n" + hdrs + "\n"
	sum := sha1.Sum([]byte(httpString))
	stringToSign := "sha1\n" + keyTime + "\n" + hex.EncodeToString(sum[:]) + "\n"
	sig = hmacSHA1Hex(hmacSHA1Hex(secretKey, keyTime), stringToSign)
	return
}

// Sign 计算 COS 原生签名的 Authorization 头（腾讯云文档 436/7778）。path 是未编码的请求路径。
func Sign(secretID, secretKey, method, path string, query url.Values, headers map[string]string, start time.Time, ttl time.Duration) string {
	keyTime, headerList, paramList, sig := signParts(secretKey, method, path, query, headers, start, ttl)
	return "q-sign-algorithm=sha1&q-ak=" + secretID + "&q-sign-time=" + keyTime + "&q-key-time=" + keyTime +
		"&q-header-list=" + headerList + "&q-url-param-list=" + paramList + "&q-signature=" + sig
}

// SignQuery 是同一签名放进地址查询串的写法（预签名地址），各值已按 COS 规则编码（分号写成 %3B）。
func SignQuery(secretID, secretKey, method, path string, query url.Values, headers map[string]string, start time.Time, ttl time.Duration) string {
	keyTime, headerList, paramList, sig := signParts(secretKey, method, path, query, headers, start, ttl)
	return "q-sign-algorithm=sha1&q-ak=" + Encode(secretID) + "&q-sign-time=" + Encode(keyTime) + "&q-key-time=" + Encode(keyTime) +
		"&q-header-list=" + Encode(headerList) + "&q-url-param-list=" + Encode(paramList) + "&q-signature=" + sig
}

// ---------------- 腾讯云 API 3.0 签名（TC3-HMAC-SHA256） ----------------

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TC3Authorization 计算腾讯云 API 3.0 POST JSON 请求的 Authorization 头（签名方法 v3，TC3-HMAC-SHA256），
// 签名头为 content-type 与 host。contentType 须与请求实际发送的 Content-Type 一致。
func TC3Authorization(secretID, secretKey, service, host, contentType string, payload []byte, ts time.Time) string {
	date := ts.UTC().Format("2006-01-02")
	canonicalRequest := "POST\n/\n\n" + "content-type:" + contentType + "\nhost:" + host + "\n\n" + "content-type;host\n" + sha256Hex(payload)
	scope := date + "/" + service + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(ts.Unix(), 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	kDate := hmacSHA256([]byte("TC3"+secretKey), date)
	kService := hmacSHA256(kDate, service)
	kSigning := hmacSHA256(kService, "tc3_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=content-type;host, Signature=" + sig
}
