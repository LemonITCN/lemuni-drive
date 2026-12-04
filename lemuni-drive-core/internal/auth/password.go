// Package auth 负责账号认证（spec §12.1）：argon2id 口令、弱口令拒绝、TOTP 两步验证（防重放）、恢复码、
// 登录限速（每 IP 每分钟 10 次；账号连续失败 5 次锁 15 分钟，之后翻倍，最长 24 小时）、
// 浏览器会话与远程客户端设备令牌的签发 / 校验 / 吊销、敏感操作 10 分钟内重新验证身份。
//
// 主体复制自同作者 MIT 仓库 Lemi（lemi-service/internal/auth），按 LemuniDrive 的账号模型改造。
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
)

// argon2id 参数（spec §12.1：m=64MB, t=3, p=2）。
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
)

// MinPasswordLen 口令最短长度。
const MinPasswordLen = 10

// HashPassword 用 argon2id 生成口令哈希（PHC 格式）。
func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	argonSem <- struct{}{}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	<-argonSem
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// argonSem 限制同时进行的 argon2 计算数，防止大量登录请求耗尽内存（每次 64 MB）。
var argonSem = make(chan struct{}, 4)

// VerifyPassword 校验口令（常量时间比较）。
func VerifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	if m == 0 || t == 0 || p == 0 || m > 256*1024 || t > 10 || p > 16 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) < 16 || len(want) > 64 {
		return false
	}
	argonSem <- struct{}{}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	<-argonSem
	return subtle.ConstantTimeCompare(got, want) == 1
}

// DummyVerify 用户不存在时也做一次等价计算，避免按耗时探测用户名。
func DummyVerify(pw string) { VerifyPassword(pw, dummyHash()) }

var (
	dummyOnce sync.Once
	dummy     string
)

func dummyHash() string {
	dummyOnce.Do(func() { dummy, _ = HashPassword("lemuni-drive-dummy-password-for-timing") })
	return dummy
}

//go:embed weak_passwords.txt
var weakList string

var weakSet = func() map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(weakList, "\n") {
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" {
			m[l] = true
		}
	}
	return m
}()

// CheckPasswordPolicy 校验口令强度：至少 10 位、不超过 256 字节、不能是常见弱口令、不能与用户名过于相似、
// 不能全是同一字符、至少包含字母 / 数字 / 符号中的两类（或不少于 16 位）。
func CheckPasswordPolicy(pw, username string) error {
	n := utf8.RuneCountInString(pw)
	if n < MinPasswordLen {
		return apierr.Newf(apierr.CodeBadRequest, "密码至少 %d 位", MinPasswordLen)
	}
	if len(pw) > 256 {
		return apierr.New(apierr.CodeBadRequest, "密码太长")
	}
	lower := strings.ToLower(pw)
	if username != "" && strings.Contains(lower, strings.ToLower(username)) && n < utf8.RuneCountInString(username)+6 {
		return apierr.New(apierr.CodeBadRequest, "密码不能与用户名过于相似")
	}
	if weakSet[lower] {
		return apierr.New(apierr.CodeBadRequest, "这是常见的弱密码，请换一个")
	}
	first, _ := utf8.DecodeRuneInString(pw)
	same := true
	classes := map[byte]bool{}
	for _, r := range pw {
		if r != first {
			same = false
		}
		switch {
		case unicode.IsDigit(r):
			classes['d'] = true
		case unicode.IsLetter(r):
			classes['l'] = true
		default:
			classes['s'] = true
		}
	}
	if same {
		return apierr.New(apierr.CodeBadRequest, "密码不能全是同一个字符")
	}
	if len(classes) < 2 && n < 16 {
		return apierr.New(apierr.CodeBadRequest, "密码至少要包含字母、数字、符号中的两类（或不少于 16 位）")
	}
	return nil
}

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,31}$`)

// CheckUsername 校验用户名：2 到 32 位小写字母、数字、下划线、点、减号，以字母或数字开头。
func CheckUsername(name string) error {
	if !usernameRe.MatchString(name) {
		return apierr.New(apierr.CodeBadRequest, "用户名只能是 2 到 32 位小写字母、数字、下划线、点或减号，并以字母或数字开头")
	}
	return nil
}
