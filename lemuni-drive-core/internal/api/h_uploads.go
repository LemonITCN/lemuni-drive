package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// 断点续传上传（spec §15）：POST /uploads 建会话 → PUT /uploads/{id}?offset= 分段 → POST /uploads/{id}/complete。
// 数据先落在 <数据目录>/spool/uploads/<会话 ID>（0600，路径由服务端生成），每段写完 fsync 后记录已接收字节数，
// 守护进程重启后可以继续。完成时整体交给引擎写入（权限、冲突策略、审计都在引擎里）。

const (
	// UploadPartSize 是建议的分段大小。
	UploadPartSize = 8 << 20
	// UploadTTL 是上传会话的有效期（每次收到数据顺延）。
	UploadTTL = 24 * time.Hour
	// maxUploadSessionSize 是单个断点续传会话的上限（防止填满磁盘之外的误用；超过请分文件）。
	maxUploadSessionSize = int64(1) << 42 // 4 TiB
)

type uploadView struct {
	ID       string    `json:"id"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Offset   int64     `json:"offset"`
	PartSize int64     `json:"part_size"`
	Conflict string    `json:"conflict"`
	Expires  time.Time `json:"expires"`
}

func viewUpload(u *store.Upload) uploadView {
	return uploadView{ID: u.ID, Path: u.Path, Size: u.Size, Offset: u.Received, PartSize: UploadPartSize, Conflict: u.Conflict, Expires: u.Expires}
}

func (s *Server) uploadDir() string { return filepath.Join(s.opt.Dir.SpoolPath(), "uploads") }

func (s *Server) hUploadCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := ident(r)
	p := principal(r)
	var in struct {
		Path     string     `json:"path"`
		Size     int64      `json:"size"`
		Conflict string     `json:"conflict"`
		ModTime  *time.Time `json:"mod_time"`
		MIME     string     `json:"mime"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Size < 0 || in.Size > maxUploadSessionSize {
		s.fail(w, r, apierr.BadRequest("size 不正确"))
		return
	}
	if s.opt.MaxUploadSize > 0 && in.Size > s.opt.MaxUploadSize {
		s.fail(w, r, apierr.New(apierr.CodeTooLarge, "文件超出上传大小上限"))
		return
	}
	c, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// 先确认对目标路径有写权限（不存在的路径也可以），免得传完才发现没权限
	t, err := s.eng.Locate(ctx, p, in.Path, engine.PermWrite)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := os.MkdirAll(s.uploadDir(), 0o700); err != nil {
		s.fail(w, r, err)
		return
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		s.fail(w, r, err)
		return
	}
	uid := hex.EncodeToString(b)
	spool := filepath.Join(s.uploadDir(), uid+".part")
	f, err := os.OpenFile(spool, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = f.Close()
	up := &store.Upload{ID: uid, UserID: ownerID(id), TokenID: p.TokenID, Source: string(p.Source), Path: t.Path(), Size: in.Size,
		Conflict: string(c), MIME: clip(in.MIME, 128), SpoolPath: spool, Expires: time.Now().Add(UploadTTL)}
	if in.ModTime != nil {
		up.ModTime = *in.ModTime
	}
	if err := s.st.CreateUpload(ctx, up); err != nil {
		_ = os.Remove(spool)
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewUpload(up))
}

// loadUpload 读会话并核对归属（只能操作自己建的会话）。
func (s *Server) loadUpload(r *http.Request) (*store.Upload, error) {
	up, err := s.st.UploadByID(r.Context(), urlParam(r, "id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, apierr.NotFound("上传会话")
		}
		return nil, err
	}
	if up.UserID != ownerID(ident(r)) || up.Expires.Before(time.Now()) {
		return nil, apierr.NotFound("上传会话")
	}
	return up, nil
}

func (s *Server) hUploadGet(w http.ResponseWriter, r *http.Request) {
	up, err := s.loadUpload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, viewUpload(up))
}

// lockUpload 同一会话同一时间只允许一个写入。
func (s *Server) lockUpload(id string) bool {
	s.uploadsMu.Lock()
	defer s.uploadsMu.Unlock()
	if s.uploading[id] {
		return false
	}
	s.uploading[id] = true
	return true
}

func (s *Server) unlockUpload(id string) {
	s.uploadsMu.Lock()
	delete(s.uploading, id)
	s.uploadsMu.Unlock()
}

func offsetErr(offset int64) *apierr.Error {
	return apierr.New(apierr.CodeConflict, "偏移与服务端已接收的字节数不一致，请从 detail.offset 继续").WithDetail("offset", offset)
}

func (s *Server) hUploadPut(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	up, err := s.loadUpload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.lockUpload(up.ID) {
		s.fail(w, r, apierr.Conflict("该上传会话正在接收另一段数据"))
		return
	}
	defer s.unlockUpload(up.ID)
	// 拿到锁后重新读一次，以数据库里的进度为准
	if up, err = s.loadUpload(r); err != nil {
		s.fail(w, r, err)
		return
	}
	off, err := qInt(r, "offset", -1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if off != up.Received {
		s.fail(w, r, offsetErr(up.Received))
		return
	}
	remain := up.Size - up.Received
	if r.ContentLength > remain {
		s.fail(w, r, apierr.New(apierr.CodeSizeMismatch, "这一段超出了声明的文件大小").WithDetail("offset", up.Received))
		return
	}
	f, err := os.OpenFile(up.SpoolPath, os.O_WRONLY, 0o600)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	// 丢弃上次异常中断后可能多写、但没有记录的部分
	if err := f.Truncate(up.Received); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := f.Seek(up.Received, io.SeekStart); err != nil {
		s.fail(w, r, err)
		return
	}
	n, cerr := io.Copy(f, io.LimitReader(r.Body, remain+1))
	if n > remain {
		_ = f.Truncate(up.Received)
		s.fail(w, r, apierr.New(apierr.CodeSizeMismatch, "这一段超出了声明的文件大小").WithDetail("offset", up.Received))
		return
	}
	if err := f.Sync(); err != nil {
		s.fail(w, r, err)
		return
	}
	received := up.Received + n
	if err := s.st.SaveUploadProgress(context.WithoutCancel(ctx), up.ID, received, nil, time.Now().Add(UploadTTL)); err != nil {
		s.fail(w, r, err)
		return
	}
	if cerr != nil {
		// 连接中断：已写入的部分保留，客户端从 offset 继续
		s.fail(w, r, apierr.New(apierr.CodeUnavailable, "接收数据时连接中断").WithDetail("offset", received))
		return
	}
	ok(w, map[string]any{"offset": received, "size": up.Size})
}

func (s *Server) hUploadComplete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	up, err := s.loadUpload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.lockUpload(up.ID) {
		s.fail(w, r, apierr.Conflict("该上传会话正在接收数据"))
		return
	}
	defer s.unlockUpload(up.ID)
	if up.Received != up.Size {
		s.fail(w, r, offsetErr(up.Received).WithDetail("size", up.Size))
		return
	}
	f, err := os.Open(up.SpoolPath)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() != up.Size {
		s.fail(w, r, apierr.New(apierr.CodeSizeMismatch, "暂存数据与声明的大小不一致，请重新上传"))
		return
	}
	e, err := s.eng.Write(ctx, principal(r), up.Path, f, engine.WriteOptions{Size: up.Size, Conflict: engine.Conflict(up.Conflict), MIME: up.MIME, ModTime: up.ModTime})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = f.Close()
	_ = os.Remove(up.SpoolPath)
	_ = s.st.DeleteUpload(context.WithoutCancel(ctx), up.ID)
	ok(w, e)
}

func (s *Server) hUploadDelete(w http.ResponseWriter, r *http.Request) {
	up, err := s.loadUpload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.lockUpload(up.ID) {
		s.fail(w, r, apierr.Conflict("该上传会话正在接收数据"))
		return
	}
	defer s.unlockUpload(up.ID)
	_ = os.Remove(up.SpoolPath)
	if err := s.st.DeleteUpload(r.Context(), up.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

// CleanupUploads 清理过期的上传会话与暂存文件（守护进程每小时调用）。
func (s *Server) CleanupUploads(ctx context.Context) (int, error) {
	ups, err := s.st.ExpiredUploads(ctx, time.Now())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, up := range ups {
		if !s.lockUpload(up.ID) {
			continue
		}
		if filepath.Dir(up.SpoolPath) == s.uploadDir() {
			_ = os.Remove(up.SpoolPath)
		}
		if err := s.st.DeleteUpload(ctx, up.ID); err == nil {
			n++
		}
		s.unlockUpload(up.ID)
	}
	return n, nil
}
