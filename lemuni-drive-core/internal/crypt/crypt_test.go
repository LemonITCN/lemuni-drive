package crypt

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func newBox(t *testing.T) *Box {
	t.Helper()
	k := bytes.Repeat([]byte{7}, KeySize)
	b, err := New(k)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealOpenRoundTrip(t *testing.T) {
	b := newBox(t)
	aad := AADInt("storages", 12, "secrets:secret_key")
	ct := b.Seal("超级机密 secret", aad)
	if !IsSealed(ct) || strings.Contains(ct, "secret") {
		t.Fatalf("密文格式不对：%s", ct)
	}
	if ct == b.Seal("超级机密 secret", aad) {
		t.Fatal("同一明文两次加密结果应不同（随机 nonce）")
	}
	pt, err := b.Open(ct, aad)
	if err != nil || pt != "超级机密 secret" {
		t.Fatalf("解密失败：%q %v", pt, err)
	}
	if s := b.Seal("", aad); s != "" {
		t.Fatal("空串加密应为空串")
	}
	if p, err := b.Open("", aad); err != nil || p != "" {
		t.Fatal("空串解密应为空串")
	}
}

func TestAADBinding(t *testing.T) {
	b := newBox(t)
	ct := b.Seal("v", AADInt("users", 1, "totp_secret"))
	for _, aad := range []string{AADInt("users", 2, "totp_secret"), AADInt("users", 1, "other"), AADInt("remotes", 1, "totp_secret")} {
		if _, err := b.Open(ct, aad); err != ErrDecrypt {
			t.Fatalf("换了附加数据应解密失败：%v", err)
		}
	}
	// 篡改
	raw := []byte(ct)
	raw[len(raw)-2] ^= 1
	if _, err := b.Open(string(raw), AADInt("users", 1, "totp_secret")); err == nil {
		t.Fatal("篡改后应解密失败")
	}
	// 不同主密钥
	other, _ := New(bytes.Repeat([]byte{8}, KeySize))
	if _, err := other.Open(ct, AADInt("users", 1, "totp_secret")); err == nil {
		t.Fatal("换主密钥应解密失败")
	}
	if _, err := b.Open("plain-text", "x"); err == nil {
		t.Fatal("非密文应报错")
	}
}

func TestMap(t *testing.T) {
	b := newBox(t)
	sealed := b.SealMap(map[string]string{"a": "1", "b": "", "c": "3"}, "t\x00id")
	if _, ok := sealed["b"]; ok {
		t.Fatal("空值应跳过")
	}
	plain, err := b.OpenMap(sealed, "t\x00id")
	if err != nil || plain["a"] != "1" || plain["c"] != "3" {
		t.Fatalf("%v %v", plain, err)
	}
	sealed["a"], sealed["c"] = sealed["c"], sealed["a"]
	if _, err := b.OpenMap(sealed, "t\x00id"); err == nil {
		t.Fatal("交换两个字段的密文应解密失败")
	}
}

func TestLoadOrCreateKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "master.key")
	k1, created, err := LoadOrCreateKey("", p)
	if err != nil || !created || len(k1) != KeySize {
		t.Fatalf("首次应生成：%v %v", created, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("主密钥文件权限应为 0600：%v", st.Mode().Perm())
		}
		_ = os.Chmod(p, 0o644)
	}
	k2, created, err := LoadOrCreateKey("", p)
	if err != nil || created || !bytes.Equal(k1, k2) {
		t.Fatal("再次读取应得到同一个密钥")
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatal("过宽的权限应被收紧")
		}
	}
	env := EncodeKey(bytes.Repeat([]byte{1}, KeySize))
	k3, created, err := LoadOrCreateKey(env, filepath.Join(t.TempDir(), "never"))
	if err != nil || created || k3[0] != 1 {
		t.Fatal("环境变量里的主密钥应直接使用")
	}
	if _, _, err := LoadOrCreateKey("dG9vIHNob3J0", p); err == nil {
		t.Fatal("长度不对的主密钥应报错")
	}
	_ = os.WriteFile(p, []byte("garbage"), 0o600)
	if _, _, err := LoadOrCreateKey("", p); err == nil {
		t.Fatal("损坏的主密钥文件应报错")
	}
}

func TestSubKeyDistinct(t *testing.T) {
	b := newBox(t)
	if bytes.Equal(b.SubKey("a"), b.SubKey("b")) {
		t.Fatal("不同用途的子密钥应不同")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("复用字段加密的用途标识应 panic")
		}
	}()
	b.SubKey("lemuni-drive/field/v1")
}
