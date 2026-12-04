// Package crypt 管理主密钥并做字段级加密（spec §12.3）：存储凭据、Cookie、令牌、两步验证密钥等。
//
// 主密钥 32 字节，来自环境变量 LEMUNI_MASTER_KEY（base64）或 <数据目录>/master.key（首次启动生成，0600）。
// 各用途的子密钥用 HKDF-SHA256 派生；每个密文都绑定附加数据（表名 + 记录 ID + 字段名），
// 密文不能挪到别的记录或别的字段上解开。
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	prefix = "enc:v1:"
	// KeySize 是主密钥长度。
	KeySize = 32
)

// ErrBadMasterKey 主密钥格式不正确。
var ErrBadMasterKey = errors.New("LEMUNI_MASTER_KEY 必须是 32 字节的 base64")

// ParseKey 解析 base64 编码的 32 字节主密钥（标准或 URL 编码，有无填充均可）。
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if k, err := enc.DecodeString(s); err == nil && len(k) == KeySize {
			return k, nil
		}
	}
	return nil, ErrBadMasterKey
}

// EncodeKey 把主密钥编码为 base64（备份 / 设置 LEMUNI_MASTER_KEY 用）。
func EncodeKey(k []byte) string { return base64.StdEncoding.EncodeToString(k) }

// LoadOrCreateKey 读取主密钥。envKey 非空时用它（不读写文件）；否则读 path，不存在则生成并以 0600 写入。
// 返回值 created 表示本次新生成了密钥。
func LoadOrCreateKey(envKey, path string) (key []byte, created bool, err error) {
	if strings.TrimSpace(envKey) != "" {
		k, err := ParseKey(envKey)
		return k, false, err
	}
	b, err := os.ReadFile(path)
	if err == nil {
		k, derr := ParseKey(string(b))
		if derr != nil {
			return nil, false, fmt.Errorf("主密钥文件 %s 内容不正确", path)
		}
		tightenPerm(path)
		return k, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("读取主密钥文件失败：%w", err)
	}
	k := make([]byte, KeySize)
	if _, err := rand.Read(k); err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	// O_EXCL：两个进程同时首次启动时只有一个能写成功，另一个读对方写好的密钥。
	tmp := path + ".tmp-" + strconv.Itoa(os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, false, err
	}
	_, werr := f.WriteString(EncodeKey(k) + "\n")
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return nil, false, err
	}
	if err := os.Link(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if errors.Is(err, os.ErrExist) {
			return LoadOrCreateKey("", path)
		}
		// 不支持硬链接的文件系统退回 Rename
		if _, statErr := os.Stat(path); statErr == nil {
			return LoadOrCreateKey("", path)
		}
		if err := writeByRename(path, k); err != nil {
			return nil, false, err
		}
		return k, true, nil
	}
	_ = os.Remove(tmp)
	return k, true, nil
}

func writeByRename(path string, k []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(EncodeKey(k)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// tightenPerm 把主密钥文件的权限收紧到 0600（Windows 由 ACL 保护，跳过）。
func tightenPerm(path string) {
	if runtime.GOOS == "windows" {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(path, 0o600)
	}
}

// Box 用主密钥派生的子密钥做 AES-256-GCM 加解密。可并发使用。
type Box struct {
	master []byte
	aead   cipher.AEAD
}

// New 用主密钥创建 Box。
func New(master []byte) (*Box, error) {
	if len(master) != KeySize {
		return nil, errors.New("crypt: 主密钥必须是 32 字节")
	}
	k, err := Derive(master, "lemuni-drive/field/v1")
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := make([]byte, len(master))
	copy(m, master)
	return &Box{master: m, aead: aead}, nil
}

// Derive 用 HKDF-SHA256 从主密钥派生 32 字节子密钥。
func Derive(master []byte, info string) ([]byte, error) {
	return hkdf.Key(sha256.New, master, nil, info, KeySize)
}

// SubKey 派生指定用途的子密钥（例如签名、下载令牌）。info 不能与字段加密的 "lemuni-drive/field/v1" 相同。
func (b *Box) SubKey(info string) []byte {
	if info == "lemuni-drive/field/v1" {
		panic("crypt: SubKey 不能复用字段加密的用途标识")
	}
	k, err := Derive(b.master, info)
	if err != nil {
		panic(err)
	}
	return k
}

// AAD 生成附加数据：表名 + 记录 ID + 字段名。
func AAD(table, id, field string) string { return table + "\x00" + id + "\x00" + field }

// AADInt 是 ID 为整数时的 AAD。
func AADInt(table string, id int64, field string) string {
	return AAD(table, strconv.FormatInt(id, 10), field)
}

// Seal 加密；空串返回空串。aad 绑定密文所属位置。
func (b *Box) Seal(plain, aad string) string {
	if plain == "" {
		return ""
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	ct := b.aead.Seal(nonce, nonce, []byte(plain), []byte(aad))
	return prefix + base64.RawStdEncoding.EncodeToString(ct)
}

// ErrDecrypt 解密失败。
var ErrDecrypt = errors.New("解密失败：主密钥不匹配或数据被篡改")

// Open 解密；空串返回空串。
func (b *Box) Open(s, aad string) (string, error) {
	if s == "" {
		return "", nil
	}
	if !strings.HasPrefix(s, prefix) {
		return "", ErrDecrypt
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(s, prefix))
	if err != nil {
		return "", ErrDecrypt
	}
	ns := b.aead.NonceSize()
	if len(raw) < ns+b.aead.Overhead() {
		return "", ErrDecrypt
	}
	pt, err := b.aead.Open(nil, raw[:ns], raw[ns:], []byte(aad))
	if err != nil {
		return "", ErrDecrypt
	}
	return string(pt), nil
}

// SealMap 把明文键值逐个加密（每个值的 AAD = aadBase + "\x00" + 键），返回密文键值；空值跳过。
func (b *Box) SealMap(plain map[string]string, aadBase string) map[string]string {
	out := make(map[string]string, len(plain))
	for k, v := range plain {
		if v == "" {
			continue
		}
		out[k] = b.Seal(v, aadBase+"\x00"+k)
	}
	return out
}

// OpenMap 解密 SealMap 的结果。
func (b *Box) OpenMap(sealed map[string]string, aadBase string) (map[string]string, error) {
	out := make(map[string]string, len(sealed))
	for k, v := range sealed {
		p, err := b.Open(v, aadBase+"\x00"+k)
		if err != nil {
			return nil, fmt.Errorf("字段 %s：%w", k, err)
		}
		out[k] = p
	}
	return out, nil
}

// IsSealed 判断字符串是否是密文。
func IsSealed(s string) bool { return strings.HasPrefix(s, prefix) }
