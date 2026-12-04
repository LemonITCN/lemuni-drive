package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// TOTP 参数（RFC 6238，与 Google Authenticator 等验证器兼容）：SHA-1、6 位、30 秒、前后各容忍 1 个时间窗。
const (
	TOTPPeriod = 30
	TOTPDigits = 6
	// Issuer 是验证器 App 里显示的发行方。
	Issuer = "LemuniDrive"
	// RecoveryCount 恢复码个数。
	RecoveryCount = 10
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret 生成 20 字节的 TOTP 密钥（base32，无填充）。
func NewTOTPSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b32.EncodeToString(b)
}

// TOTPURL 生成验证器 App 扫码用的 otpauth 链接。
func TOTPURL(account, secret string) string {
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", Issuer)
	v.Set("algorithm", "SHA1")
	v.Set("digits", "6")
	v.Set("period", "30")
	return "otpauth://totp/" + url.PathEscape(Issuer+":"+account) + "?" + v.Encode()
}

// HOTP 按 RFC 4226 计算 counter 对应的 digits 位验证码。
func HOTP(key []byte, counter uint64, digits int) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	m := hmac.New(sha1.New, key)
	m.Write(buf[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod)
}

func decodeSecret(secret string) ([]byte, bool) {
	s := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	s = strings.TrimRight(s, "=")
	key, err := b32.DecodeString(s)
	if err != nil || len(key) == 0 {
		return nil, false
	}
	return key, true
}

// MatchTOTP 校验 6 位验证码（允许前后各一个时间窗）。返回匹配的时间步；
// lastStep 是该账号上次用过的时间步，不大于它的一律拒绝（同一码不能重复使用）。
func MatchTOTP(secret, code string, lastStep int64, now time.Time) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != TOTPDigits {
		return 0, false
	}
	key, ok := decodeSecret(secret)
	if !ok {
		return 0, false
	}
	cur := now.Unix() / TOTPPeriod
	matched := int64(0)
	for _, d := range []int64{-1, 0, 1} {
		step := cur + d
		if step <= lastStep {
			continue
		}
		// 三个时间窗都算一遍，避免按耗时推断匹配的是哪一窗
		if hmac.Equal([]byte(HOTP(key, uint64(step), TOTPDigits)), []byte(code)) && matched == 0 {
			matched = step
		}
	}
	return matched, matched != 0
}

// CodeAt 生成某时刻的验证码（测试与命令行自检用）。
func CodeAt(secret string, t time.Time) string {
	key, _ := decodeSecret(secret)
	return HOTP(key, uint64(t.Unix()/TOTPPeriod), TOTPDigits)
}

// NewRecoveryCodes 生成 10 个一次性恢复码，返回明文（只显示一次）与哈希（存库）。
func NewRecoveryCodes() (plain []string, hashes []string) {
	for i := 0; i < RecoveryCount; i++ {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		s := strings.ToLower(b32.EncodeToString(b))[:10]
		code := s[:5] + "-" + s[5:]
		plain = append(plain, code)
		hashes = append(hashes, HashRecoveryCode(code))
	}
	return
}

// HashRecoveryCode 恢复码本身是高熵随机串（50 位），SHA-256 即可；输入去掉空白与减号、不区分大小写。
func HashRecoveryCode(code string) string {
	c := strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code)))
	sum := sha256.Sum256([]byte("lemuni-drive-recovery:" + c))
	return hex.EncodeToString(sum[:])
}

// looksLikeRecovery 判断输入是否像恢复码（10 位 base32，可带减号）。
func looksLikeRecovery(code string) bool {
	c := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code))
	return len(c) == 10
}
