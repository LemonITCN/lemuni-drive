package auth

import (
	"crypto/subtle"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// 首次打开 Web 端时的一次性初始化令牌（spec §10.3）：写在数据目录的 setup-token（0600），打印在本机终端 / 界面，
// 初始化完成后删除。完成前 Web 端只提供初始化页，且必须带这个令牌。

// EnsureSetupToken 读取已有的初始化令牌；不存在则生成并以 0600 写入。返回令牌明文。
func EnsureSetupToken(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); len(t) >= 32 {
			return t, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	tok := RandomToken(24)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tok, nil
}

// CheckSetupToken 常量时间比较初始化令牌；文件不存在（已初始化）时一律返回 false。
func CheckSetupToken(path, tok string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	want := strings.TrimSpace(string(b))
	got := strings.TrimSpace(tok)
	if len(want) < 32 || len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// RemoveSetupToken 初始化完成后删除初始化令牌。
func RemoveSetupToken(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
