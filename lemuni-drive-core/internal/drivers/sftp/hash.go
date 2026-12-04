package sftp

import (
	"bytes"
	"context"
	"encoding/hex"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// hashCommands 是各算法在服务器上可尝试的命令（GNU coreutils 优先，其次 BSD / macOS）。
var hashCommands = map[string][]string{
	vfs.HashSHA256: {"sha256sum --", "shasum -a 256 --"},
	vfs.HashSHA1:   {"sha1sum --", "shasum -a 1 --"},
	vfs.HashMD5:    {"md5sum --", "md5 -q --"},
}

var hashLen = map[string]int{vfs.HashSHA256: 64, vfs.HashSHA1: 40, vfs.HashMD5: 32}

// shellQuote 用单引号包住参数（POSIX shell），参数内部的单引号先结束引号、转义后再重新开始引号。
// 路径不含 NUL（vfs.CleanPath 已拒绝控制字符）。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Hash 实现 vfs.Hasher：通过 SSH 在服务器上执行 sha256sum 等命令。账号不允许执行命令（只开放 SFTP）、
// 服务器不是 POSIX shell、命令不存在时返回 ErrNotSupported，由引擎退回下载计算。
func (s *Storage) Hash(ctx context.Context, p string, algo string) (string, error) {
	cmds, ok := hashCommands[algo]
	if !ok {
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "不支持的哈希算法 %s", algo)
	}
	if !s.serverHash || s.execBroken.Load() {
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "服务器端哈希未开启或不可用")
	}
	e, err := s.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	if e.IsDir {
		return "", vfs.Wrap("hash", p, vfs.ErrIsDir, nil)
	}
	c, err := s.get(ctx)
	if err != nil {
		return "", err
	}
	full := s.abs(p)
	anyRan := false
	for _, cmd := range cmds {
		out, ran, err := runCommand(ctx, c, cmd+" "+shellQuote(full))
		if ctx.Err() != nil {
			return "", vfs.Wrap("hash", p, vfs.ErrUnavailable, ctx.Err())
		}
		anyRan = anyRan || ran
		if err != nil {
			continue
		}
		f := strings.Fields(string(out))
		if len(f) == 0 {
			continue
		}
		h := strings.ToLower(strings.TrimPrefix(f[0], "\\"))
		if len(h) != hashLen[algo] {
			continue
		}
		if _, err := hex.DecodeString(h); err != nil {
			continue
		}
		return h, nil
	}
	if !anyRan {
		// 连会话都开不了（服务器禁止 exec），以后不再尝试
		s.execBroken.Store(true)
	}
	return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "服务器上无法计算 %s 哈希", algo)
}

// runCommand 在新会话里执行命令，返回标准输出。ran 表示服务器接受了 exec 请求。
func runCommand(ctx context.Context, c *conn, cmd string) (out []byte, ran bool, err error) {
	sess, err := c.ssh.NewSession()
	if err != nil {
		return nil, false, err
	}
	defer sess.Close()
	var stdout bytes.Buffer
	sess.Stdout = &limitedBuffer{b: &stdout, max: 4096}
	if err := sess.Start(cmd); err != nil {
		return nil, false, err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		sess.Close()
		return nil, true, ctx.Err()
	}
	return stdout.Bytes(), true, err
}

// limitedBuffer 只保留前 max 字节，防止异常输出占用内存。
type limitedBuffer struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if rem := l.max - l.b.Len(); rem > 0 {
		if len(p) > rem {
			l.b.Write(p[:rem])
		} else {
			l.b.Write(p)
		}
	}
	return len(p), nil
}
