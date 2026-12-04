package lemuni

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 可续传分片上传：映射到服务器的断点续传上传会话（POST /uploads → PUT /uploads/{id}?offset= → POST /uploads/{id}/complete）。
// 服务器按字节偏移顺序接收，分片 n 的偏移是 (n-1)*PartSize；已接收的字节数在服务器上持久化，
// 本机守护进程或服务器重启后都能从断点继续。合并（complete）前服务器上的目标路径看不到这个文件。

type uploadView struct {
	ID       string `json:"id"`
	Size     int64  `json:"size"`
	Offset   int64  `json:"offset"`
	PartSize int64  `json:"part_size"`
}

type upload struct {
	s    *Storage
	path string
	id   string
	size int64
	part int64

	mu     sync.Mutex
	offset int64 // 服务器已接收的字节数；< 0 表示需要重新查询
}

// CreateUpload 实现 vfs.MultipartPutter。
func (s *Storage) CreateUpload(ctx context.Context, p string, opt vfs.PutOptions) (vfs.MultipartUpload, error) {
	if opt.Size < 0 {
		return nil, vfs.Errorf("upload", p, vfs.ErrNotSupported, "分片上传需要预先知道大小")
	}
	in := map[string]any{"path": s.uni(p), "size": opt.Size, "conflict": conflict(opt.Overwrite), "mime": opt.MIME}
	if !opt.ModTime.IsZero() {
		in["mod_time"] = opt.ModTime.UTC().Format(time.RFC3339Nano)
	}
	var v uploadView
	if err := s.post(ctx, "upload", p, "/uploads", in, &v); err != nil {
		return nil, err
	}
	return s.newUpload(p, v)
}

// ResumeUpload 实现 vfs.MultipartPutter。
func (s *Storage) ResumeUpload(ctx context.Context, p string, id string) (vfs.MultipartUpload, error) {
	var v uploadView
	if err := s.get(ctx, "upload", p, "/uploads/"+url.PathEscape(id), nil, &v); err != nil {
		return nil, err
	}
	return s.newUpload(p, v)
}

func (s *Storage) newUpload(p string, v uploadView) (*upload, error) {
	if v.ID == "" || v.PartSize <= 0 || v.Size < 0 || v.Offset < 0 || v.Offset > v.Size {
		return nil, vfs.Errorf("upload", p, vfs.ErrUnavailable, "服务器返回的上传会话不正确")
	}
	return &upload{s: s, path: p, id: v.ID, size: v.Size, part: v.PartSize, offset: v.Offset}, nil
}

func (u *upload) ID() string      { return u.id }
func (u *upload) PartSize() int64 { return u.part }

// Completed 返回服务器已完整接收的分片（偏移之前的整片；全部收完时含最后一片）。
func (u *upload) Completed() []int {
	u.mu.Lock()
	off := u.offset
	u.mu.Unlock()
	if off <= 0 {
		return nil
	}
	var out []int
	n := int((u.size + u.part - 1) / u.part)
	for i := 1; i <= n; i++ {
		end := min(int64(i)*u.part, u.size)
		if end <= off {
			out = append(out, i)
		}
	}
	return out
}

func (u *upload) refresh(ctx context.Context) (int64, error) {
	var v uploadView
	if err := u.s.get(ctx, "upload", u.path, "/uploads/"+url.PathEscape(u.id), nil, &v); err != nil {
		return 0, err
	}
	u.mu.Lock()
	u.offset = v.Offset
	u.mu.Unlock()
	return v.Offset, nil
}

// PutPart 实现 vfs.MultipartUpload。服务器上次只收到这一片的一部分时，跳过已收到的字节继续传。
func (u *upload) PutPart(ctx context.Context, n int, data io.Reader, size int64) error {
	if n < 1 {
		return vfs.Errorf("upload", u.path, vfs.ErrInvalidPath, "分片编号从 1 开始")
	}
	start := int64(n-1) * u.part
	want := min(u.part, u.size-start)
	if start >= u.size || size != want {
		return vfs.Errorf("upload", u.path, vfs.ErrSizeMismatch, "分片 %d 的大小应为 %d", n, want)
	}
	u.mu.Lock()
	off := u.offset
	u.mu.Unlock()
	if off < 0 {
		var err error
		if off, err = u.refresh(ctx); err != nil {
			return err
		}
	}
	end := start + size
	switch {
	case off >= end:
		_, _ = io.Copy(io.Discard, io.LimitReader(data, size))
		return nil // 这一片服务器已经收全
	case off < start:
		return vfs.Errorf("upload", u.path, vfs.ErrConflict, "服务器只收到 %d 字节，需要先补传前面的分片", off)
	case off > start:
		if _, err := io.CopyN(io.Discard, data, off-start); err != nil {
			return vfs.Errorf("upload", u.path, vfs.ErrSizeMismatch, "分片数据比声明的短")
		}
	}
	remain := end - off
	sr := &sizedReader{src: data, size: remain, path: u.path}
	var res struct {
		Offset int64 `json:"offset"`
	}
	err := u.s.c.JSON(ctx, remote.Request{Method: http.MethodPut, Path: "/uploads/" + url.PathEscape(u.id),
		Query: url.Values{"offset": {strconv.FormatInt(off, 10)}}, Body: sr, Size: remain,
		Header: http.Header{"Content-Type": {"application/octet-stream"}}}, &res)
	if err != nil || sr.err != nil {
		u.mu.Lock()
		u.offset = -1 // 不确定服务器收到了多少，下一次先查询
		var ae *remote.APIError
		if errors.As(err, &ae) {
			if o, ok := ae.Offset(); ok {
				u.offset = o
			}
		}
		u.mu.Unlock()
		if sr.err != nil {
			if errors.Is(sr.err, vfs.ErrSizeMismatch) {
				return sr.err
			}
			return &vfs.Error{Op: "upload", Path: u.path, Err: sr.err, Message: "读取源数据失败"}
		}
		return remote.WrapError("upload", u.path, err)
	}
	u.mu.Lock()
	u.offset = res.Offset
	u.mu.Unlock()
	if res.Offset != end {
		return vfs.Errorf("upload", u.path, vfs.ErrConflict, "服务器已接收 %d 字节，与预期的 %d 不一致", res.Offset, end)
	}
	return nil
}

// Complete 实现 vfs.MultipartUpload：服务器把暂存的数据整体写进目标存储（权限、冲突策略、审计在服务器上）。
func (u *upload) Complete(ctx context.Context) (vfs.Entry, error) {
	var e vfs.Entry
	if err := u.s.post(ctx, "upload", u.path, "/uploads/"+url.PathEscape(u.id)+"/complete", map[string]any{}, &e); err != nil {
		return vfs.Entry{}, err
	}
	return fix(e), nil
}

// Abort 实现 vfs.MultipartUpload。
func (u *upload) Abort(ctx context.Context) error {
	err := u.s.c.JSON(ctx, remote.Request{Method: http.MethodDelete, Path: "/uploads/" + url.PathEscape(u.id)}, nil)
	if errors.Is(err, vfs.ErrNotExist) {
		return nil
	}
	return remote.WrapError("upload", u.path, err)
}
