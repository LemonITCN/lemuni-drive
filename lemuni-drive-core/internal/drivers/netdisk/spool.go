package netdisk

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// spooled 是暂存到本地的上传数据。
type spooled struct {
	f    *os.File
	size int64
	md5  string
	sha1 string
}

func (s *spooled) close() {
	if s == nil || s.f == nil {
		return
	}
	name := s.f.Name()
	s.f.Close()
	os.Remove(name)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// spool 把 r 完整写进暂存文件并算出 MD5 / SHA1。size >= 0 时长度不符返回 ErrSizeMismatch。
// 读源失败、取消、长度不符都发生在碰网盘之前，所以网盘上不会留下任何东西。
func spool(ctx context.Context, dir string, r io.Reader, size int64) (*spooled, error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			dir = ""
		}
	}
	f, err := os.CreateTemp(dir, "lemuni-upload-*")
	if err != nil {
		return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "无法创建暂存文件")
	}
	sp := &spooled{f: f}
	hm, hs := md5.New(), sha1.New()
	w := io.MultiWriter(f, hm, hs)
	src := io.Reader(ctxReader{ctx, r})
	var n int64
	if size >= 0 {
		n, err = io.CopyN(w, src, size+1)
		if errors.Is(err, io.EOF) {
			err = nil
		}
	} else {
		n, err = io.Copy(w, src)
	}
	if err != nil {
		sp.close()
		if ctx.Err() != nil {
			return nil, &vfs.Error{Op: "put", Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: ctx.Err()}
		}
		if vfs.KindOf(err) != nil {
			return nil, err
		}
		return nil, &vfs.Error{Op: "put", Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
	}
	if size >= 0 && n != size {
		sp.close()
		return nil, vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", n, size)
	}
	sp.size = n
	sp.md5 = hex.EncodeToString(hm.Sum(nil))
	sp.sha1 = hex.EncodeToString(hs.Sum(nil))
	return sp, nil
}
