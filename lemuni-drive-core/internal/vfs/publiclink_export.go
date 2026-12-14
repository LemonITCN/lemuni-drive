package vfs

import "context"

// PublicLinkFunc 为批量导出目录下的一个文件 p（存储内路径）生成访问链接：不检查对象是否存在，签名在本机计算，
// 不发请求，可以并发调用。选项在 PublicLinkBatch 时已经给定并校验过。
type PublicLinkFunc func(ctx context.Context, p string) (PublicLink, error)

// PublicLinkExporter 是 PublicLinker 的可选扩展：批量导出目录里全部文件的访问链接（docs/spec.md §8.5「导出访问链接」）。
// PublicLinkBatch 对目录 dir（存储内路径；账号型存储不能是根目录）查一次域名列表，并按 opt 校验域名、能否签名与有效期
// （不对的直接返回 ErrInvalidArgument，不必等到第一个文件），返回逐个文件生成地址的函数；返回的函数只能用于 dir 以下的文件。
// 后端不支持访问链接时返回 ErrNotSupported。objfs.FS 与账号型存储（objacct.FS）实现了它；
// 没实现它的驱动由引擎退回逐个调用 PublicLinker.PublicLink（每个文件都会查一次，慢但结果相同）。
type PublicLinkExporter interface {
	PublicLinkBatch(ctx context.Context, dir string, opt PublicLinkOptions) (PublicLinkFunc, error)
}
