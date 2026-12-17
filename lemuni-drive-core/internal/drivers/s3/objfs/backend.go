// Package objfs 把「对象存储的最小原语」（HEAD / GET 区间 / PUT / 带分隔符的列表 / 服务端复制 / 批量删除 /
// 分片上传 / 预签名）组装成完整的 vfs.Storage。s3（minio-go）、cos（S3 兼容接口）、oss（原生 V4 签名）
// 三个驱动各自实现 Backend，目录语义、分片写入、递归删除 / 移动 / 复制、断点续传全部在这里只写一遍。
//
// 目录约定（与各家控制台一致）：
//   - 目录用以 / 结尾的空对象（目录占位对象）表示，Mkdir 写占位对象；
//   - 没有占位对象、但有以「目录/」为前缀的对象时，也视为目录（隐含目录，兼容别的工具写进来的数据）；
//   - 删除 / 移走目录里最后一个条目时补写父目录的占位对象，避免父目录随之消失。
package objfs

import (
	"context"
	"errors"
	"io"
	"time"
)

// Object 是一个对象的元数据。
type Object struct {
	Key          string
	Size         int64
	ModTime      time.Time
	ETag         string // 去掉引号
	StorageClass string
	ContentType  string
	// MD5 是后端确认等于内容 MD5 的值（小写十六进制）；不能确认时为空（分片上传、KMS 加密等 ETag 不是 MD5）。
	MD5 string
	// CRC64 是 CRC-64/ECMA-182 的十六进制（阿里云 OSS、腾讯云 COS 返回时填）。
	CRC64 string
}

// ListItem 是列表里的一项：对象，或（带分隔符列出时）公共前缀。
type ListItem struct {
	Object
	// Prefix 为 true 表示公共前缀（Key 以 / 结尾），只有 Key 有意义。
	Prefix bool
}

// GetInfo 是一次 GET 的响应信息。
type GetInfo struct {
	// Length 是响应体的字节数（Content-Length）；未知为 -1。
	Length int64
	// Ranged 表示服务端按请求的区间返回了 206；为 false 时响应体是整个对象（服务端忽略了 Range）。
	Ranged bool
	// Object 是对象元数据（Size 是整个对象的大小，未知为 -1）。
	Object Object
}

// Part 是分片上传里已经完成的一片。
type Part struct {
	Number int
	ETag   string
	Size   int64
}

// PutOptions 是单次 PUT / 建立分片上传的选项。
type PutOptions struct {
	ContentType string
}

// ErrRangeNotSatisfiable 由 Backend.Get 在服务端返回 416 时返回（区间起点不小于对象大小，或对空对象请求区间）。
var ErrRangeNotSatisfiable = errors.New("range_not_satisfiable")

// Backend 是对象存储的最小原语。所有方法的错误必须是 *vfs.Error（或能 errors.Is 到 vfs.Err*），
// 对象不存在必须能 errors.Is(err, vfs.ErrNotExist)。错误里不得出现密钥与签名。
type Backend interface {
	// Head 查询对象元数据。
	Head(ctx context.Context, key string) (Object, error)
	// Get 读取对象。off == 0 且 n < 0 时不带 Range；否则请求 [off, off+n)（n < 0 表示到末尾）。
	Get(ctx context.Context, key string, off, n int64) (io.ReadCloser, GetInfo, error)
	// Put 用一次请求写入整个对象（后端负责 Content-MD5 与重试，每次发送都从 body.Reader() 重新读）。
	Put(ctx context.Context, key string, body *Body, opt PutOptions) (Object, error)
	// List 列出以 prefix 开头的对象：recursive 为 false 时以 / 为分隔符（返回公共前缀）。
	// 从 startAfter 之后（不含）开始，最多返回 max 项；more 表示后面还有。
	List(ctx context.Context, prefix string, recursive bool, startAfter string, max int) (items []ListItem, more bool, err error)
	// Copy 服务端复制（src 带 Size，后端据此决定单次复制还是分片复制）。
	Copy(ctx context.Context, src Object, dstKey string) error
	// Delete 删除一个对象；对象不存在视为成功。
	Delete(ctx context.Context, key string) error
	// DeleteBatch 批量删除（最多 1000 个）；不存在的对象视为成功。
	DeleteBatch(ctx context.Context, keys []string) error

	// InitUpload 建立分片上传，返回 uploadID。
	InitUpload(ctx context.Context, key string, opt PutOptions) (string, error)
	// UploadPart 上传一片（后端负责 Content-MD5 与重试），返回 ETag。同一会话的不同分片会并发调用。
	UploadPart(ctx context.Context, key, uploadID string, n int, body *Body) (string, error)
	// ListParts 列出已上传的分片（按编号升序，后端负责翻页）。会话不存在返回 ErrNotExist。
	ListParts(ctx context.Context, key, uploadID string) ([]Part, error)
	// CompleteUpload 合并分片。
	CompleteUpload(ctx context.Context, key, uploadID string, parts []Part) error
	// AbortUpload 放弃分片上传。
	AbortUpload(ctx context.Context, key, uploadID string) error

	// Presign 生成 GET 预签名地址。disposition 非空时让服务端返回该 Content-Disposition。
	Presign(ctx context.Context, key string, expires time.Duration, disposition string) (string, error)
}
