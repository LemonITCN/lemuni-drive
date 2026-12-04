package baidu

// 上传：先暂存到本机（预上传必须先给出每片 MD5），再 precreate → locateupload → superfile2 逐片 → create。
// 文件在 create 之前不可见，所以数据源出错、取消、长度不符时不会以正式文件名留下半个文件。
// precreate 同时带上整文件 MD5 与前 256 KiB 的 MD5，百度云端已有相同内容时直接秒传（return_type=2）。

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	sliceMD5Len = 256 << 10
	mib         = int64(1) << 20
)

// blockSizeFor 选择分片大小：百度要求分片数不超过 1024，普通用户分片固定 4 MiB（单文件 4 GB），
// 会员可用 16 MiB / 32 MiB 的分片上传更大的文件。超过账号权益时由百度返回错误，驱动不做任何绕过。
func blockSizeFor(size int64) int64 {
	switch {
	case size <= 4*mib*1024:
		return 4 * mib
	case size <= 16*mib*1024:
		return 16 * mib
	default:
		return 32 * mib
	}
}

// spooled 是暂存到本机的上传数据。
type spooled struct {
	f        *os.File
	own      bool // 是否由驱动创建（用完删除）
	size     int64
	md5      string
	sliceMD5 string
	blocks   []string
	bsize    int64
}

func (sp *spooled) close() {
	if sp.f != nil && sp.own {
		name := sp.f.Name()
		sp.f.Close()
		os.Remove(name)
	}
}

// ctxReader 在 ctx 取消后让读取尽快失败。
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

// sliceHasher 只对前 sliceMD5Len 字节做 MD5。
type sliceHasher struct {
	h hash.Hash
	n int64
}

func (s *sliceHasher) Write(p []byte) (int, error) {
	if rest := sliceMD5Len - s.n; rest > 0 {
		q := p
		if int64(len(q)) > rest {
			q = q[:rest]
		}
		s.h.Write(q)
		s.n += int64(len(q))
	}
	return len(p), nil
}

// spool 把数据写进暂存文件并算出各种 MD5。数据长度与 opt.Size 不符时返回 ErrSizeMismatch。
func (s *storage) spool(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (*spooled, error) {
	dir := s.deps.SpoolDir
	f, err := os.CreateTemp(dir, "lemuni-baidu-*.tmp")
	if err != nil {
		return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "创建本机暂存文件失败")
	}
	sp := &spooled{f: f, own: true}
	full := md5.New()
	sl := &sliceHasher{h: md5.New()}
	src := io.Reader(ctxReader{ctx, r})
	if opt.Size >= 0 {
		src = io.LimitReader(src, opt.Size+1)
	}
	n, err := io.Copy(io.MultiWriter(f, full, sl), src)
	if err != nil {
		sp.close()
		if ctx.Err() != nil {
			return nil, wrapErr("put", p, ctx.Err())
		}
		return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "读取要上传的数据失败：%s", netErrText(err))
	}
	if opt.Size >= 0 && n != opt.Size {
		sp.close()
		return nil, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", n, opt.Size)
	}
	sp.size = n
	sp.md5 = hex.EncodeToString(full.Sum(nil))
	sp.sliceMD5 = hex.EncodeToString(sl.h.Sum(nil))
	sp.bsize = blockSizeFor(n)
	if n > sp.bsize*1024 {
		sp.close()
		return nil, vfs.Errorf("put", p, vfs.ErrTooLarge, "文件超过百度网盘单文件上限")
	}
	buf := make([]byte, sp.bsize)
	for off := int64(0); off < n; off += sp.bsize {
		m := min(sp.bsize, n-off)
		if _, err := f.ReadAt(buf[:m], off); err != nil {
			sp.close()
			return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "读本机暂存文件失败")
		}
		sum := md5.Sum(buf[:m])
		sp.blocks = append(sp.blocks, hex.EncodeToString(sum[:]))
	}
	return sp, nil
}

func (s *storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	if err := vfs.ValidName(vfs.Base(p)); err != nil {
		return vfs.Entry{}, err
	}
	if strings.ContainsAny(vfs.Base(p), "\\?|\"<>:*") {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrInvalidPath, "百度网盘文件名不能包含 \\ ? | \" < > : *")
	}
	full := s.full(p)
	// 先检查目标：同名目录不能被文件覆盖；不允许覆盖时已存在即失败。
	if f, err := s.remoteStat(ctx, full); err == nil {
		if f.IsDir != 0 {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrExist, "同名目录已存在")
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrExist, "文件已存在")
		}
	} else {
		var ae *apiError
		if !errors.As(err, &ae) || !ae.notFound() {
			return vfs.Entry{}, wrapErr("put", p, err)
		}
	}

	sp, err := s.spool(ctx, p, r, opt)
	if err != nil {
		return vfs.Entry{}, err
	}
	defer sp.close()
	if sp.size == 0 {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrNotSupported, "百度网盘不支持空文件")
	}
	if want := strings.ToLower(opt.Hashes[vfs.HashMD5]); want != "" && want != sp.md5 {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrConflict, "数据与给定的 MD5 不一致")
	}
	f, err := s.upload(ctx, full, sp, opt)
	s.forget(full)
	if err != nil {
		return vfs.Entry{}, wrapErr("put", p, err)
	}
	s.remember(full, f)
	if opt.Progress != nil {
		opt.Progress(sp.size)
	}
	return entryOf(p, f), nil
}

func (s *storage) upload(ctx context.Context, full string, sp *spooled, opt vfs.PutOptions) (rfile, error) {
	rtype := "0" // 同名冲突时报错
	if opt.Overwrite {
		rtype = "3" // 覆盖
	}
	blockJSON, _ := json.Marshal(sp.blocks)
	mtime := opt.ModTime
	if mtime.IsZero() {
		mtime = time.Now()
	}
	form := url.Values{"path": {full}, "size": {itoa(sp.size)}, "isdir": {"0"}, "autoinit": {"1"},
		"block_list": {string(blockJSON)}, "rtype": {rtype}, "content-md5": {sp.md5}, "slice-md5": {sp.sliceMD5},
		"local_mtime": {itoa(mtime.Unix())}, "target_path": {vfs.Dir(full)}}
	pre, err := s.c.precreate(ctx, form)
	if err != nil {
		return rfile{}, err
	}
	if pre.ReturnType == 2 {
		// 秒传：云端已有相同内容，文件已经建好。核对一下大小。
		f := pre.Info
		if f.Path != full || f.FsID == 0 {
			if f, err = s.remoteStat(ctx, full); err != nil {
				return rfile{}, err
			}
		}
		if int64(f.Size) != sp.size {
			return rfile{}, fmt.Errorf("秒传后文件大小 %d 与实际 %d 不一致", f.Size, sp.size)
		}
		return f, nil
	}
	if pre.UploadID == "" {
		return rfile{}, errors.New("百度网盘没有返回上传任务编号")
	}
	need := make([]int, 0, len(sp.blocks))
	for _, b := range pre.BlockList {
		if int(b) < 0 || int(b) >= len(sp.blocks) {
			return rfile{}, fmt.Errorf("百度网盘要求上传不存在的分片 %d", b)
		}
		need = append(need, int(b))
	}
	if len(need) == 0 {
		for i := range sp.blocks { // 没说要哪些片就全部上传，多传不会出错
			need = append(need, i)
		}
	}

	host := s.c.uploadHost(ctx, full, pre.UploadID)
	buf := make([]byte, sp.bsize)
	var done int64
	for _, idx := range need {
		off := int64(idx) * sp.bsize
		n := min(sp.bsize, sp.size-off)
		if _, err := sp.f.ReadAt(buf[:n], off); err != nil {
			return rfile{}, errors.New("读本机暂存文件失败")
		}
		if err := s.uploadPart(ctx, host, full, pre.UploadID, idx, buf[:n], sp.blocks[idx]); err != nil {
			return rfile{}, err
		}
		done += n
		if opt.Progress != nil && done < sp.size {
			opt.Progress(done)
		}
	}

	form = url.Values{"path": {full}, "size": {itoa(sp.size)}, "isdir": {"0"}, "block_list": {string(blockJSON)},
		"uploadid": {pre.UploadID}, "rtype": {rtype}, "local_mtime": {itoa(mtime.Unix())}, "target_path": {vfs.Dir(full)}}
	f, err := s.c.createFile(ctx, form)
	if err != nil {
		return rfile{}, err
	}
	if f.Path != "" && f.Path != full {
		// rtype=0/3 不会改名；万一被改名，删掉改名后的文件，报错。
		_ = s.c.fileManager(ctx, "delete", []string{f.Path}, "")
		return rfile{}, errors.New("百度网盘把文件保存成了其他名字")
	}
	if f.Size != 0 && int64(f.Size) != sp.size {
		return rfile{}, fmt.Errorf("百度网盘记录的大小 %d 与实际 %d 不一致", f.Size, sp.size)
	}
	if f.Path == "" {
		f.Path = full
	}
	if f.Size == 0 {
		f.Size = bdInt(sp.size)
	}
	f.IsDir = 0
	return f, nil
}

type partResp struct {
	MD5 string `json:"md5"`
}

func (s *storage) uploadPart(ctx context.Context, host, full, uploadID string, idx int, data []byte, wantMD5 string) error {
	q := url.Values{"method": {"upload"}, "type": {"tmpfile"}, "path": {full},
		"uploadid": {uploadID}, "partseq": {strconv.Itoa(idx)}}
	if s.c.web {
		q.Set("uploadsign", "0")
	}
	b := &body{multipart: func() (io.Reader, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", "blob")
		fw.Write(data)
		mw.Close()
		return &buf, mw.FormDataContentType()
	}}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := sleepCtx(ctx, httpRetryBase<<attempt); err != nil {
				return err
			}
		}
		var part partResp
		err := s.c.call(ctx, http.MethodPost, host+"/rest/2.0/pcs/superfile2", q, b, false, &part)
		if err == nil {
			if !strings.EqualFold(part.MD5, wantMD5) {
				lastErr = &vfs.Error{Op: "put", Kind: vfs.ErrConflict, Message: fmt.Sprintf("第 %d 片上传后校验不一致", idx+1)}
				continue
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ae *apiError
		if errors.As(err, &ae) && ae.Code != 31363 && ae.Code != 31190 {
			return err // 业务错误重试也没用（限流已在 call 里退避过）
		}
		lastErr = err
	}
	return lastErr
}

// randomString 用密码学随机数生成字符串。
func randomString(chars string, n int) (string, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(chars)))
	for i := range out {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = chars[k.Int64()]
	}
	return string(out), nil
}
