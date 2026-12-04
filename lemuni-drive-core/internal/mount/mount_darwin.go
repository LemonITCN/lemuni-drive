//go:build darwin

package mount

// macOS 挂载方式调研结论（2026-12，macOS 27.2 实测）：
//
//  1. 普通用户可以不用 sudo 挂载本机 NFS：/sbin/mount_nfs 不是 setuid 程序，但 macOS 允许用户把文件系统挂载到
//     自己拥有的目录上（mount(2) 对非 root 用户要求挂载点归本人所有，并自动加上 nosuid、nodev）。
//     命令形如 mount_nfs -o port=P,mountport=P,vers=3,tcp,locallocks 127.0.0.1:/<导出路径> <挂载点>，
//     卸载用 umount <挂载点>，同样不需要 sudo。internal/mount 的 TestNFSMountDarwin 是对应的真实挂载测试。
//  2. 因此 macOS 默认用 NFS 回环（内核自带，无需安装任何扩展，不需要用户在「隐私与安全性」里批准内核扩展）。
//  3. 已安装 FUSE-T（/usr/local/lib/libfuse-t.dylib）或 macFUSE（/usr/local/lib/libfuse.2.dylib）且程序以 cgo + -tags cgofuse
//     编译时，可选 backend=fuse（cgofuse 运行时 dlopen 动态库，但编译期需要 fuse.h，所以默认构建不带它）。
//  4. 都不行时用 backend=webdav：Finder「前往 → 连接服务器」输入状态里的地址与口令。
//
// NFS 方式的安全措施见 nfsserver.go（随机导出路径、只允许挂载一次、随机句柄前缀、只接受回环连接）。

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

func autoBackend() string { return BackendNFS }

func isCaseInsensitiveOS() bool { return true }

// DefaultMountPoint 返回默认挂载点 ~/LemuniDrive/<名字>。
func DefaultMountPoint(name string) (string, error) { return defaultUnixMountPoint(name) }

var fuseLibs = []string{"/usr/local/lib/libfuse-t.dylib", "/usr/local/lib/libfuse.2.dylib", "/usr/local/lib/libosxfuse.2.dylib"}

func fuseLibAvailable() (string, bool) {
	for _, p := range fuseLibs {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// Backends 返回本机可用的挂载方式。
func Backends() []BackendInfo {
	out := []BackendInfo{{Kind: BackendNFS, Available: true, Default: true}}
	fi := BackendInfo{Kind: BackendFUSE}
	if !cgofuseCompiled {
		fi.Reason = "本程序编译时没有启用 FUSE 支持（需要 cgo 与 -tags cgofuse）；请使用 nfs"
	} else if _, ok := fuseLibAvailable(); !ok {
		fi.Reason = "未安装 FUSE-T 或 macFUSE（可从 https://www.fuse-t.org 安装 FUSE-T）；不安装也可以使用默认的 nfs"
	} else {
		fi.Available = true
	}
	out = append(out, fi, BackendInfo{Kind: BackendWebDAV, Available: true})
	return out
}

func newBackend(kind string, cfg Config, c *vfscache.Cache, log *slog.Logger) (backend, error) {
	switch kind {
	case BackendNFS:
		return &nfsMountBackend{c: c, cfg: cfg, log: log, mp: cfg.MountPoint}, nil
	case BackendFUSE:
		if !cgofuseCompiled {
			return nil, fmt.Errorf("本程序编译时没有启用 FUSE 支持（需要 cgo、-tags cgofuse 与 FUSE-T 或 macFUSE 的头文件）；请使用 nfs 挂载")
		}
		if _, ok := fuseLibAvailable(); !ok {
			return nil, fmt.Errorf("未安装 FUSE-T 或 macFUSE；请安装后重试，或使用默认的 nfs 挂载")
		}
		if err := prepareDirMountPoint(cfg.MountPoint); err != nil {
			return nil, err
		}
		return newDarwinFUSE(cfg, c, log)
	case BackendWebDAV:
		return newWebDAVBackend(cfg, c, log), nil
	}
	return nil, fmt.Errorf("macOS 不支持挂载方式 %s（可选 nfs、fuse、webdav）", kind)
}

// nfsMountBackend 启动本机 NFS 服务并用系统 mount_nfs 挂载。
type nfsMountBackend struct {
	c   *vfscache.Cache
	cfg Config
	log *slog.Logger
	mp  string
	srv *nfsServer
}

func (b *nfsMountBackend) Kind() string        { return BackendNFS }
func (b *nfsMountBackend) MountPoint() string  { return b.mp }
func (b *nfsMountBackend) WebDAV() *WebDAVInfo { return nil }

func (b *nfsMountBackend) Start(ctx context.Context) error {
	if err := prepareDirMountPoint(b.mp); err != nil {
		return err
	}
	b.srv = newNFSServer(b.c, b.log)
	if err := b.srv.start(); err != nil {
		return fmt.Errorf("启动本机 NFS 服务失败: %w", err)
	}
	port := strconv.Itoa(b.srv.port)
	opts := []string{
		"port=" + port, "mountport=" + port, "vers=3", "tcp",
		"locallocks", "soft", "intr", "timeo=600", "retrans=3", "deadtimeout=60",
		"nosuid", "nodev", "noquota",
	}
	if b.c.ReadOnly() {
		opts = append(opts, "rdonly")
	}
	mctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(mctx, "/sbin/mount_nfs", "-o", strings.Join(opts, ","), "127.0.0.1:"+b.srv.export, b.mp)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		b.srv.stop()
		msg := strings.TrimSpace(strings.ReplaceAll(out.String(), b.srv.export, "<导出路径>"))
		return fmt.Errorf("mount_nfs 挂载失败: %v %s", err, msg)
	}
	return nil
}

func (b *nfsMountBackend) Stop(ctx context.Context, force bool) error {
	if b.srv == nil {
		return nil
	}
	args := []string{b.mp}
	if force {
		args = []string{"-f", b.mp}
	}
	out, err := exec.CommandContext(ctx, "/sbin/umount", args...).CombinedOutput()
	if err != nil && force {
		out2, err2 := exec.CommandContext(ctx, "/usr/sbin/diskutil", "unmount", "force", b.mp).CombinedOutput()
		if err2 == nil {
			err = nil
		} else {
			out = append(out, out2...)
		}
	}
	if err != nil {
		return fmt.Errorf("卸载 %s 失败（可能仍有程序在使用）: %s", b.mp, strings.TrimSpace(string(out)))
	}
	b.srv.stop()
	b.srv = nil
	return nil
}
