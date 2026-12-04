package aliyundrive

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 空内容的 SHA1。
const emptySHA1 = "da39a3ee5e6b4b0d3255bfef95601890afd80709"

// maxParts 是单个文件的分片数上限。
const maxParts = 10000

// choosePartSize 返回分片大小：默认 10 MiB，超过分片数上限时按 MiB 向上放大。
func choosePartSize(size int64) int64 {
	ps := int64(partSize)
	if size > ps*maxParts {
		ps = (size + maxParts - 1) / maxParts
		ps = (ps + (1<<20 - 1)) &^ (1<<20 - 1)
	}
	return ps
}

// proofCode 计算秒传校验码（proof_version v1）：
// 取 md5(access_token) 十六进制的前 16 位作为无符号整数，对文件大小取模得到偏移，取该偏移起最多 8 字节做 base64。
func proofCode(tok string, ra io.ReaderAt, base, size int64) (string, error) {
	if size <= 0 {
		return "", nil
	}
	sum := md5.Sum([]byte(tok))
	v, err := strconv.ParseUint(hex.EncodeToString(sum[:])[:16], 16, 64)
	if err != nil {
		return "", err
	}
	off := int64(v % uint64(size))
	end := off + 8
	if end > size {
		end = size
	}
	buf := make([]byte, end-off)
	n, err := ra.ReadAt(buf, base+off)
	if n != len(buf) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// spool 把大小未知的数据暂存到本地文件，同时算出 SHA1。
func (s *storage) spool(ctx context.Context, p string, r io.Reader) (*os.File, int64, string, error) {
	dir := s.deps.SpoolDir
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.CreateTemp(dir, "aliyundrive-put-*")
	if err != nil {
		return nil, 0, "", vfs.Errorf("put", p, vfs.ErrUnavailable, "创建暂存文件失败：%v", err)
	}
	h := sha1.New()
	n, err := io.Copy(io.MultiWriter(f, h), ctxReader{ctx: ctx, r: r})
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, 0, "", vfs.Errorf("put", p, vfs.ErrUnavailable, "读取源数据失败：%v", err)
	}
	return f, n, hex.EncodeToString(h.Sum(nil)), nil
}

func (s *storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
	}
	name := vfs.Base(p)
	parent, err := s.mkdirAll(ctx, vfs.Dir(p))
	if err != nil {
		return vfs.Entry{}, err
	}
	existingID := ""
	if ex, err := s.resolveFresh(ctx, p); err == nil {
		if ex.isDir() {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "同名目录已存在")
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
		}
		existingID = ex.FileID
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return vfs.Entry{}, err
	}

	size := opt.Size
	sha := strings.ToLower(opt.Hashes[vfs.HashSHA1])
	var (
		ra   io.ReaderAt
		base int64
	)
	if size < 0 {
		f, n, h, err := s.spool(ctx, p, r)
		if err != nil {
			return vfs.Entry{}, err
		}
		defer func() { f.Close(); os.Remove(f.Name()) }()
		r, ra, base, size, sha = f, f, 0, n, h
	} else if rs, ok := r.(interface {
		io.ReaderAt
		io.Seeker
	}); ok {
		if pos, err := rs.Seek(0, io.SeekCurrent); err == nil {
			ra, base = rs, pos
		}
	}
	if size == 0 {
		sha = emptySHA1
	}
	rapid := len(sha) == 40 && (ra != nil || size == 0)

	ps := choosePartSize(size)
	nparts := int((size + ps - 1) / ps)
	if nparts < 1 {
		nparts = 1
	}
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	mode := "refuse"
	if opt.Overwrite {
		mode = "overwrite"
	}
	firstBatch := nparts
	if firstBatch > 20 {
		firstBatch = 20
	}
	parts := make([]map[string]any, 0, firstBatch)
	for i := 1; i <= firstBatch; i++ {
		parts = append(parts, map[string]any{"part_number": i})
	}
	build := bodyFunc(func(tok string) (any, error) {
		body := map[string]any{
			"drive_id":        d,
			"parent_file_id":  parent.FileID,
			"name":            name,
			"type":            "file",
			"check_name_mode": mode,
			"size":            size,
			"part_info_list":  parts,
		}
		if rapid {
			pc, err := proofCode(tok, ra, base, size)
			if err == nil {
				body["content_hash_name"] = "sha1"
				body["content_hash"] = strings.ToUpper(sha)
				body["proof_code"] = pc
				body["proof_version"] = "v1"
			}
		}
		return body, nil
	})
	var cr afile
	if err := s.call(ctx, "put", p, s.path(opCreate), build, &cr, true); err != nil {
		return vfs.Entry{}, err
	}
	if cr.Exist && !opt.Overwrite {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
	}
	if cr.FileID == "" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrUnavailable, "阿里云盘没有返回文件 ID")
	}
	s.dropLink(existingID)
	if cr.RapidUpload {
		f, err := s.get(ctx, p, cr.FileID)
		if err != nil {
			return vfs.Entry{}, err
		}
		if f.ParentFileID == "" {
			f.ParentFileID = parent.FileID
		}
		s.cache.put(p, f)
		if opt.Progress != nil {
			opt.Progress(size)
		}
		return toEntry(p, f), nil
	}

	up := &uploader{s: s, p: p, drive: d, fileID: cr.FileID, uploadID: cr.UploadID, nparts: nparts, urls: map[int]string{}}
	for _, pi := range cr.PartInfoList {
		up.urls[pi.PartNumber] = pi.UploadURL
	}
	ent, err := up.run(ctx, r, size, ps, opt.Progress)
	if err != nil {
		// 合并前的文件不可见；能删掉的待上传记录顺手删掉（绝不删除被覆盖的旧文件）。
		if cr.FileID != existingID {
			cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = s.deleteID(cctx, p, cr.FileID)
			cancel()
		}
		return vfs.Entry{}, err
	}
	if ent.ParentFileID == "" {
		ent.ParentFileID = parent.FileID
	}
	if ent.Name == "" {
		ent.Name = name
	}
	if ent.Type == "" {
		ent.Type = "file"
	}
	s.cache.put(p, ent)
	return toEntry(p, ent), nil
}

type uploader struct {
	s        *storage
	p        string
	drive    string
	fileID   string
	uploadID string
	nparts   int
	urls     map[int]string
}

func (u *uploader) run(ctx context.Context, r io.Reader, size, ps int64, progress func(int64)) (afile, error) {
	buf := make([]byte, min(ps, max(size, 1)))
	var written int64
	for n := 1; n <= u.nparts; n++ {
		chunk := ps
		if rest := size - written; rest < chunk {
			chunk = rest
		}
		data := buf[:chunk]
		if _, err := io.ReadFull(ctxReader{ctx: ctx, r: r}, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return afile{}, vfs.Errorf("put", u.p, vfs.ErrSizeMismatch, "数据比声明的大小（%d 字节）短", size)
			}
			if ctx.Err() != nil {
				return afile{}, vfs.Wrap("put", u.p, vfs.ErrUnavailable, ctx.Err())
			}
			return afile{}, vfs.Errorf("put", u.p, vfs.ErrUnavailable, "读取源数据失败：%v", err)
		}
		if n == u.nparts {
			var one [1]byte
			if k, _ := io.ReadFull(r, one[:]); k > 0 {
				return afile{}, vfs.Errorf("put", u.p, vfs.ErrSizeMismatch, "数据比声明的大小（%d 字节）长", size)
			}
		}
		if err := u.putPart(ctx, n, data); err != nil {
			return afile{}, err
		}
		written += chunk
		if progress != nil {
			progress(written)
		}
	}
	var f afile
	body := map[string]any{"drive_id": u.drive, "file_id": u.fileID, "upload_id": u.uploadID}
	if err := u.s.call(ctx, "put", u.p, u.s.path(opComplete), body, &f, true); err != nil {
		return afile{}, err
	}
	if f.FileID == "" {
		f.FileID = u.fileID
	}
	if f.Size == 0 {
		f.Size = size
	}
	return f, nil
}

// refreshURLs 取第 n 片起若干片的上传地址。
func (u *uploader) refreshURLs(ctx context.Context, n int) error {
	end := n + 19
	if end > u.nparts {
		end = u.nparts
	}
	list := make([]map[string]any, 0, end-n+1)
	for i := n; i <= end; i++ {
		list = append(list, map[string]any{"part_number": i})
	}
	var r struct {
		PartInfoList []partInfo `json:"part_info_list"`
	}
	body := map[string]any{"drive_id": u.drive, "file_id": u.fileID, "upload_id": u.uploadID, "part_info_list": list}
	if err := u.s.call(ctx, "put", u.p, u.s.path(opUploadURL), body, &r, true); err != nil {
		return err
	}
	for _, pi := range r.PartInfoList {
		u.urls[pi.PartNumber] = pi.UploadURL
	}
	if u.urls[n] == "" {
		return vfs.Errorf("put", u.p, vfs.ErrUnavailable, "阿里云盘没有返回第 %d 片的上传地址", n)
	}
	return nil
}

func (u *uploader) putPart(ctx context.Context, n int, data []byte) error {
	expired := 0
	for attempt := 0; ; attempt++ {
		if u.urls[n] == "" {
			if err := u.refreshURLs(ctx, n); err != nil {
				return err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.urls[n], bytes.NewReader(data))
		if err != nil {
			return vfs.Wrap("put", u.p, vfs.ErrUnavailable, errors.New("上传地址格式不正确"))
		}
		req.ContentLength = int64(len(data))
		// 上传地址是预签名地址，签名里 Content-Type 为空，不能带。
		req.Header.Del("Content-Type")
		resp, err := u.s.hc.Do(req)
		if err != nil {
			if attempt < maxAttempts-1 && ctx.Err() == nil && backoff(ctx, attempt, 0) == nil {
				continue
			}
			return netErr("put", u.p, err)
		}
		body, _ := readBody(resp)
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			return nil
		case resp.StatusCode == http.StatusConflict && bytes.Contains(body, []byte("PartAlreadyExist")):
			return nil
		case resp.StatusCode == http.StatusForbidden:
			// 上传地址过期，重新获取。
			u.urls[n] = ""
			expired++
			if expired <= 3 {
				attempt--
				continue
			}
			return vfs.Errorf("put", u.p, vfs.ErrPermission, "上传地址被拒绝")
		case resp.StatusCode == 429 || resp.StatusCode >= 500:
			if attempt < maxAttempts-1 && backoff(ctx, attempt, retryAfter(resp.Header)) == nil {
				continue
			}
			if resp.StatusCode == 429 {
				return &vfs.Error{Op: "put", Path: u.p, Kind: vfs.ErrRateLimited, Message: "上传被限流", Retry: 10 * time.Second}
			}
			return vfs.Errorf("put", u.p, vfs.ErrUnavailable, "上传第 %d 片失败（HTTP %d）", n, resp.StatusCode)
		default:
			return vfs.Errorf("put", u.p, vfs.ErrUnavailable, "上传第 %d 片失败（HTTP %d）", n, resp.StatusCode)
		}
	}
}
