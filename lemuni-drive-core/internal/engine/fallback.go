package engine

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"hash/crc64"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 能力兜底：驱动缺少某个可选接口或有特殊要求时的通用实现（spec §6）。

var crcTable = crc64.MakeTable(crc64.ECMA)

// NewHasher 返回算法对应的哈希器；不认识的算法返回 nil。crc64 为 ECMA（与 COS / OSS 一致），结果是十进制字符串以外的
// 小写十六进制——对象存储返回的 crc64 是十进制，比较时用 HashEqual。
func NewHasher(algo string) hash.Hash {
	switch algo {
	case vfs.HashMD5:
		return md5.New()
	case vfs.HashSHA1:
		return sha1.New()
	case vfs.HashSHA256:
		return sha256.New()
	case vfs.HashCRC64:
		return crc64.New(crcTable)
	}
	return nil
}

// HashEqual 比较两个同算法的哈希值（不区分大小写；crc64 允许十进制与十六进制互比）。
func HashEqual(algo, a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	if algo != vfs.HashCRC64 {
		return false
	}
	pa, ok1 := parseCRC(a)
	pb, ok2 := parseCRC(b)
	return ok1 && ok2 && pa == pb
}

func parseCRC(s string) (uint64, bool) {
	if len(s) == 16 {
		if v, err := strconv.ParseUint(s, 16, 64); err == nil {
			return v, true
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil
}

// multiHasher 同时计算多种哈希。
type multiHasher map[string]hash.Hash

func newMultiHasher(algos ...string) multiHasher {
	m := multiHasher{}
	for _, a := range algos {
		if h := NewHasher(a); h != nil {
			m[a] = h
		}
	}
	return m
}

func (m multiHasher) Write(p []byte) (int, error) {
	for _, h := range m {
		h.Write(p)
	}
	return len(p), nil
}

func (m multiHasher) sums() map[string]string {
	out := make(map[string]string, len(m))
	for a, h := range m {
		out[a] = hex.EncodeToString(h.Sum(nil))
	}
	return out
}

// putFile 写入文件，并按驱动特性兜底：需要预知大小或哈希时先暂存到 spool 并计算；不支持空文件、超出单文件上限时报错。
func (e *Engine) putFile(ctx context.Context, in *instance, st vfs.Storage, inner string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	f := in.features()
	if f.MaxFileSize > 0 && opt.Size > f.MaxFileSize {
		return vfs.Entry{}, vfs.Errorf("put", inner, vfs.ErrTooLarge, "文件超过该存储的单文件上限 %d 字节", f.MaxFileSize)
	}
	if opt.Size == 0 && f.NoEmptyFile {
		return vfs.Entry{}, vfs.Errorf("put", inner, vfs.ErrNotSupported, "该存储不支持空文件")
	}
	var missing []string
	for _, a := range f.NeedHash {
		if opt.Hashes[a] == "" && NewHasher(a) != nil {
			missing = append(missing, a)
		}
	}
	if (f.NeedSize && opt.Size < 0) || len(missing) > 0 || (f.NoEmptyFile && opt.Size < 0) || (f.MaxFileSize > 0 && opt.Size < 0) {
		tmp, size, sums, err := e.spool(ctx, r, missing)
		if err != nil {
			return vfs.Entry{}, err
		}
		defer func() {
			tmp.Close()
			os.Remove(tmp.Name())
		}()
		if opt.Size >= 0 && size != opt.Size {
			return vfs.Entry{}, vfs.Errorf("put", inner, vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", size, opt.Size)
		}
		if size == 0 && f.NoEmptyFile {
			return vfs.Entry{}, vfs.Errorf("put", inner, vfs.ErrNotSupported, "该存储不支持空文件")
		}
		if f.MaxFileSize > 0 && size > f.MaxFileSize {
			return vfs.Entry{}, vfs.Errorf("put", inner, vfs.ErrTooLarge, "文件超过该存储的单文件上限 %d 字节", f.MaxFileSize)
		}
		opt.Size = size
		h := make(map[string]string, len(opt.Hashes)+len(sums))
		for k, v := range opt.Hashes {
			h[k] = v
		}
		for k, v := range sums {
			h[k] = v
		}
		opt.Hashes = h
		r = tmp
	}
	ent, err := st.Put(ctx, inner, r, opt)
	in.noteErr(err)
	return ent, err
}

// spool 把数据写进暂存文件并计算哈希，返回已回到开头的文件。
func (e *Engine) spool(ctx context.Context, r io.Reader, algos []string) (*os.File, int64, map[string]string, error) {
	tmp, err := os.CreateTemp(e.SpoolDir(), "put-*.part")
	if err != nil {
		return nil, 0, nil, vfs.Wrap("spool", "", vfs.ErrUnavailable, err)
	}
	_ = tmp.Chmod(0o600)
	mh := newMultiHasher(algos...)
	n, err := io.Copy(io.MultiWriter(tmp, mh), ctxReader{ctx, r})
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, 0, nil, err
	}
	return tmp, n, mh.sums(), nil
}

// ctxReader 在 ctx 取消后让读取返回错误。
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

// hashOf 计算文件哈希：驱动 Hasher → 条目自带 → 读取全文计算。
func (e *Engine) hashOf(ctx context.Context, l *loc, st vfs.Storage, algo string) (string, error) {
	if NewHasher(algo) == nil {
		if h, ok := st.(vfs.Hasher); ok {
			v, err := h.Hash(ctx, l.inner, algo)
			l.inst.noteErr(err)
			return v, err
		}
		return "", vfs.Errorf("hash", l.uni(l.inner), vfs.ErrNotSupported, "不支持的哈希算法 %s", algo)
	}
	if h, ok := st.(vfs.Hasher); ok {
		v, err := h.Hash(ctx, l.inner, algo)
		if err == nil {
			l.inst.noteErr(nil)
			return strings.ToLower(v), nil
		}
		if !errors.Is(err, vfs.ErrNotSupported) {
			l.inst.noteErr(err)
			return "", err
		}
	}
	ent, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return "", err
	}
	if ent.IsDir {
		return "", vfs.Errorf("hash", l.uni(l.inner), vfs.ErrIsDir, "目录没有哈希")
	}
	if v := ent.Hashes[algo]; v != "" {
		return strings.ToLower(v), nil
	}
	rc, err := st.Open(ctx, l.inner, vfs.ReadOptions{Length: -1})
	l.inst.noteErr(err)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := NewHasher(algo)
	if _, err := io.Copy(h, ctxReader{ctx, rc}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// streamCopyFile 用读写复制单个文件（同一存储无 Copier 时，或跨存储时）。
func (e *Engine) streamCopyFile(ctx context.Context, src *loc, sst vfs.Storage, dst *loc, dstSt vfs.Storage, ent vfs.Entry, overwrite bool, progress func(int64)) (vfs.Entry, error) {
	rc, err := sst.Open(ctx, src.inner, vfs.ReadOptions{Length: -1})
	src.inst.noteErr(err)
	if err != nil {
		return vfs.Entry{}, err
	}
	defer rc.Close()
	return e.putFile(ctx, dst.inst, dstSt, dst.inner, rc, vfs.PutOptions{
		Size: ent.Size, ModTime: ent.ModTime, Hashes: ent.Hashes, Overwrite: overwrite, MIME: ent.MIME, Progress: progress,
	})
}

// listAll 列出目录全部子项（跟随分页，过滤内部目录）。
func listAll(ctx context.Context, in *instance, st vfs.Storage, dir string, max int) ([]vfs.Entry, error) {
	var out []vfs.Entry
	cursor := ""
	for {
		page, err := st.List(ctx, dir, vfs.ListOptions{Cursor: cursor, Limit: 1000})
		in.noteErr(err)
		if err != nil {
			return nil, err
		}
		for _, ent := range page.Entries {
			if vfs.IsInternal(ent.Path) {
				continue
			}
			out = append(out, ent)
		}
		if page.Next == "" || page.Next == cursor {
			return out, nil
		}
		if max > 0 && len(out) >= max {
			return out, nil
		}
		cursor = page.Next
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}
