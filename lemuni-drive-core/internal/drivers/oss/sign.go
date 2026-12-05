package oss

// OSS V4 签名（OSS4-HMAC-SHA256），改编自 Lemi（MIT，同作者）lemi-service/internal/backup/target/oss.go。
// 依据阿里云文档「在 Header 中包含 V4 签名」「在 URL 中包含 V4 签名」（2026-11 查证）：
//   规范请求 = 方法 \n 规范 URI(/bucket/key) \n 规范查询串 \n 规范头(每行以 \n 结尾) \n 附加头 \n 负载哈希
//   待签字符串 = "OSS4-HMAC-SHA256" \n 时间 \n 日期/地域/oss/aliyun_v4_request \n hex(sha256(规范请求))
//   签名密钥 = HMAC(HMAC(HMAC(HMAC("aliyun_v4"+SK, 日期), 地域), "oss"), "aliyun_v4_request")
// 规范请求用文档示例逐字节核对过（oss_test.go）。

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	signAlgo     = "OSS4-HMAC-SHA256"
	unsignedBody = "UNSIGNED-PAYLOAD"
	timeFormat   = "20060102T150405Z"
	dateFormat   = "20060102"
)

// uriEncode 按 RFC 3986 编码，只保留 A-Z a-z 0-9 - _ . ~；keepSlash 时 / 不编码。
func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || (keepSlash && c == '/') {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// canonicalQuery 生成规范查询串：名称和值分别编码，按编码后的名称排序；只有名称没有值的不带 =。
func canonicalQuery(q url.Values) string {
	type kv struct{ k, v string }
	var items []kv
	for k, vs := range q {
		ek := uriEncode(k, false)
		for _, v := range vs {
			items = append(items, kv{ek, uriEncode(v, false)})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].k != items[j].k {
			return items[i].k < items[j].k
		}
		return items[i].v < items[j].v
	})
	parts := make([]string, len(items))
	for i, it := range items {
		if it.v == "" {
			parts[i] = it.k
		} else {
			parts[i] = it.k + "=" + it.v
		}
	}
	return strings.Join(parts, "&")
}

// canonicalRequest 按 OSS V4 文档拼规范请求。headers 的键必须是小写。
// 参与签名的头：x-oss-*、content-type、content-md5（存在才参与），以及 additional 里列出的头。
func canonicalRequest(method, canonicalURI string, q url.Values, headers map[string]string, additional []string, payload string) string {
	signed := map[string]bool{}
	for k := range headers {
		if strings.HasPrefix(k, "x-oss-") || k == "content-type" || k == "content-md5" {
			signed[k] = true
		}
	}
	for _, k := range additional {
		signed[k] = true
	}
	names := make([]string, 0, len(signed))
	for k := range signed {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k)
		ch.WriteByte(':')
		ch.WriteString(strings.TrimSpace(headers[k]))
		ch.WriteByte('\n')
	}
	add := append([]string(nil), additional...)
	sort.Strings(add)
	return strings.Join([]string{method, canonicalURI, canonicalQuery(q), ch.String(), strings.Join(add, ";"), payload}, "\n")
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func signingKey(secret, date, region string) []byte {
	k := hmacSHA256([]byte("aliyun_v4"+secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, "oss")
	return hmacSHA256(k, "aliyun_v4_request")
}

func stringToSign(ts, scope, cr string) string {
	sum := sha256.Sum256([]byte(cr))
	return signAlgo + "\n" + ts + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
}

// signer 持有签名所需的密钥（只在内存里，不出现在日志与错误里）。
type signer struct {
	ak, sk string
	region string
	bucket string
	now    func() time.Time
}

func (s *signer) canonicalURI(key string) string {
	if s.bucket == "" {
		// 服务级请求（ListBuckets）：规范 URI 不含存储桶
		return "/" + uriEncode(key, true)
	}
	if key == "" {
		return "/" + s.bucket + "/"
	}
	return "/" + s.bucket + "/" + uriEncode(key, true)
}

// signHeader 给请求加上 x-oss-date、x-oss-content-sha256 与 Authorization 头。
func (s *signer) signHeader(req *http.Request, key string, q url.Values) {
	now := s.now().UTC()
	ts, date := now.Format(timeFormat), now.Format(dateFormat)
	req.Header.Set("x-oss-date", ts)
	req.Header.Set("x-oss-content-sha256", unsignedBody)
	headers := map[string]string{}
	for k, vs := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-oss-") || lk == "content-type" || lk == "content-md5" {
			headers[lk] = strings.Join(vs, ",")
		}
	}
	cr := canonicalRequest(req.Method, s.canonicalURI(key), q, headers, nil, unsignedBody)
	scope := date + "/" + s.region + "/oss/aliyun_v4_request"
	sig := hex.EncodeToString(hmacSHA256(signingKey(s.sk, date, s.region), stringToSign(ts, scope, cr)))
	req.Header.Set("Authorization", signAlgo+" Credential="+s.ak+"/"+scope+", Signature="+sig)
}

// presignQuery 生成 URL 中包含 V4 签名的查询参数（GET，不签任何请求头）。q 里已有的参数（如
// response-content-disposition）一并参与签名。返回完整查询参数（含 x-oss-signature）。
func (s *signer) presignQuery(method, key string, q url.Values, expires time.Duration) url.Values {
	now := s.now().UTC()
	ts, date := now.Format(timeFormat), now.Format(dateFormat)
	scope := date + "/" + s.region + "/oss/aliyun_v4_request"
	out := url.Values{}
	for k, vs := range q {
		out[k] = append([]string(nil), vs...)
	}
	out.Set("x-oss-signature-version", signAlgo)
	out.Set("x-oss-credential", s.ak+"/"+scope)
	out.Set("x-oss-date", ts)
	out.Set("x-oss-expires", strconv.FormatInt(int64(expires/time.Second), 10))
	cr := canonicalRequest(method, s.canonicalURI(key), out, nil, nil, unsignedBody)
	out.Set("x-oss-signature", hex.EncodeToString(hmacSHA256(signingKey(s.sk, date, s.region), stringToSign(ts, scope, cr))))
	return out
}
