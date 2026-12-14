// Package lemuni 是「LemuniDrive 服务器」驱动（spec §6.1、§11）：远程服务器上当前账号可见的每个存储
// 在本机命名空间里表现为 /<服务器名>/<存储名>/...，全部操作经服务器的 HTTP 接口（internal/remote.Client，
// 设备令牌鉴权）中转，本机不直连这些存储。
//
// 这个驱动不能在「添加存储」里手动添加（DriverInfo.Hidden）：存储实例由 remote.Manager 在
// 添加服务器后通过 OpenRemote 创建。
//
// 路径映射：驱动收到的是相对存储根的路径 p，发给服务器的是服务器上的统一路径 /<存储名><p>；
// 服务器返回的统一路径去掉第一段还原成相对路径。
package lemuni

import (
	"context"
	"io"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func init() { vfs.Register(driver{}) }

type driver struct{}

var _ remote.StorageOpener = driver{}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: remote.DriverID, Name: "LemuniDrive 服务器", NameEN: "LemuniDrive server", Group: "lemuni",
		Network: true, Icon: "lemuni", Hidden: true, Fields: []vfs.Field{},
		// 远程存储实际能做什么按服务器上的驱动 ID 判断；这里声明 share 供转发
		Links: []string{vfs.LinkCapShare}}
}

// Features 远程存储的能力由服务器的引擎兜底（暂存、哈希、分片），本机这边没有额外要求。
func (driver) Features(vfs.Config) vfs.Features { return vfs.Features{} }

// Open 不支持手动添加：远程服务器上的存储由「添加服务器」自动产生。
func (driver) Open(context.Context, vfs.Config, vfs.Deps) (vfs.Storage, error) {
	return nil, vfs.Errorf("open", "", vfs.ErrNotSupported, "LemuniDrive 服务器的存储由「添加服务器」自动产生，不能单独添加")
}

// OpenRemote 实现 remote.StorageOpener。
func (driver) OpenRemote(c *remote.Client, storage string, readOnly bool) (vfs.Storage, vfs.Features) {
	return New(c, storage), vfs.Features{ReadOnly: readOnly}
}

// Storage 是服务器上的一个存储。
type Storage struct {
	c    *remote.Client
	name string // 服务器上的存储名

	playMu    sync.Mutex
	playCache map[string]playCached // 路径 → 服务器签发的播放地址（media.go）
}

// New 在已登录的客户端上打开服务器的存储 name。
func New(c *remote.Client, name string) *Storage { return &Storage{c: c, name: name} }

var (
	_ vfs.Storage         = (*Storage)(nil)
	_ vfs.Mover           = (*Storage)(nil)
	_ vfs.Copier          = (*Storage)(nil)
	_ vfs.Linker          = (*Storage)(nil)
	_ vfs.Quotaer         = (*Storage)(nil)
	_ vfs.Searcher        = (*Storage)(nil)
	_ vfs.Trasher         = (*Storage)(nil)
	_ vfs.Sharer          = (*Storage)(nil)
	_ vfs.Hasher          = (*Storage)(nil)
	_ vfs.MultipartPutter = (*Storage)(nil)
	_ vfs.URLFetcher      = (*Storage)(nil)
	_ vfs.Tester          = (*Storage)(nil)
)

// Close 实现 vfs.Storage（客户端由 remote.Manager 管理，这里没有要释放的）。
func (s *Storage) Close() error { return nil }

// uni 把相对存储根的路径换成服务器上的统一路径。
func (s *Storage) uni(p string) string {
	if p == "" || p == "/" {
		return "/" + s.name
	}
	return "/" + s.name + p
}

// rel 把服务器返回的统一路径还原成相对存储根的路径（去掉第一段）。
func rel(u string) string {
	if len(u) < 2 || u[0] != '/' {
		return "/"
	}
	for i := 1; i < len(u); i++ {
		if u[i] == '/' {
			return u[i:]
		}
	}
	return "/"
}

// fix 把服务器返回的条目改成相对路径。
func fix(e vfs.Entry) vfs.Entry {
	e.Path = rel(e.Path)
	if e.Path == "/" {
		e.Name, e.IsDir = "", true
	}
	e.Extra = nil
	return e
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }
func (emptyReader) Close() error             { return nil }
