// Package smb 是 SMB 驱动（Windows 共享、群晖 / 威联通等 NAS 的 SMB 共享，docs/drivers/smb.md），
// 基于 github.com/cloudsoda/go-smb2（SMB 2/3，NTLM 认证，BSD-2-Clause 许可），连接管理改造自 Lemi（MIT，同作者）
// 的备份目标 backup/target/smb.go。
//
// 要点：
//   - 只经 Deps.Dial 拿 TCP 连接（出站防护由引擎装好），握手、挂载共享；一个存储共用一条会话
//     （go-smb2 支持同一会话上并发请求），连接断开后下次操作自动重连，幂等操作重连后再试一次；
//   - SMB 3 服务器要求加密时自动加密（由 go-smb2 协商）；
//   - 写入先写同目录临时名（.lemuni-part-*），写完核对大小再改名；数据源出错或 ctx 取消时删除临时文件；
//   - 同一共享内的文件复制走服务端复制（FSCTL_SRV_COPYCHUNK），服务器不支持时退回经本机读写；
//   - 密码不进日志与错误。
package smb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cloudsoda/go-smb2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// tmpPrefix 是写入过程中的临时文件前缀，List 时隐藏。
const tmpPrefix = ".lemuni-part-"

// forbiddenChars 是 SMB（Windows 文件名规则）不允许出现在文件名里的字符。
const forbiddenChars = `\/:*?"<>|`

func init() { vfs.Register(driver{}) }

type driver struct{}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID:      "smb",
		Name:    "SMB 共享",
		NameEN:  "SMB share",
		Group:   "protocol",
		Network: true,
		Icon:    "smb",
		Fields: []vfs.Field{
			{Key: "host", Label: "主机", LabelEN: "Host", Type: "text", Required: true, Endpoint: true, Placeholder: "192.168.1.10",
				Help: "NAS 或 Windows 电脑的 IP / 主机名，不要带 \\\\ 与共享名。", HelpEN: "IP or host name of the NAS / Windows PC, without \\\\ or the share."},
			{Key: "port", Label: "端口", LabelEN: "Port", Type: "number", Default: 445, Endpoint: true,
				Help:   "SMB 端口，默认 445，一般不用改。只支持 SMB 2 / 3，不支持只开 139 端口的老设备（SMB 1）。",
				HelpEN: "SMB port, 445 by default; rarely needs changing. Only SMB 2 / 3 is supported, not legacy SMB 1 devices on port 139."},
			{Key: "share", Label: "共享名", LabelEN: "Share", Type: "text", Required: true, Endpoint: true, Placeholder: "public",
				Help:   "共享文件夹的名字，例如 \\\\nas\\public 里的 public；在 NAS 的共享文件夹设置或 Windows 文件夹属性「共享」页里查看。",
				HelpEN: "Share name, for example public in \\\\nas\\public, as set in the NAS shared folder settings or the Windows folder Sharing tab."},
			{Key: "username", Label: "用户名", LabelEN: "Username", Type: "text", Default: "guest",
				Help:   "NAS 或 Windows 上有权访问该共享的账号。来宾访问填 guest（密码留空）。Windows 用微软账号登录时填微软账号的邮箱。",
				HelpEN: "An account with access to the share on the NAS or Windows PC. Use guest with an empty password for guest access."},
			{Key: "password", Label: "密码", LabelEN: "Password", Type: "password", Secret: true,
				Help:   "上面账号的密码，来宾访问留空。Windows 用微软账号登录时是微软账号的密码，不是 PIN。",
				HelpEN: "Password of the account above; empty for guest access. For a Microsoft account on Windows use its password, not the PIN."},
			{Key: "domain", Label: "域", LabelEN: "Domain", Type: "text", Advanced: true,
				Help: "加入了 Windows 域的服务器填域名；工作组环境留空。", HelpEN: "Windows domain name if the server is joined to a domain; leave empty in a workgroup or on a NAS."},
			{Key: "root", Label: "根目录", LabelEN: "Root folder", Type: "text", Placeholder: "photos/2026",
				Help: "共享里作为存储根的子目录，留空为共享根目录。", HelpEN: "Sub-folder inside the share used as the root; empty means the share root."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	// Windows 与 Samba（默认配置）都不区分大小写、不接受 Windows 保留字符，结尾的点与空格会被去掉
	return vfs.Features{CaseInsensitive: true, NameMaxLen: 255, ForbiddenChars: forbiddenChars, NoTrailingDotSpace: true, DirMtime: true}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	bad := func(format string, args ...any) (vfs.Storage, error) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	host := cfg.String("host")
	if host == "" {
		return bad("请填写 SMB 服务器地址")
	}
	if strings.ContainsAny(host, "/\\ \t@") {
		return bad("主机只填 IP 或主机名，不要带 \\\\、协议与共享名")
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	port := cfg.Int("port", 445)
	if port <= 0 || port > 65535 {
		return bad("端口必须在 1-65535 之间")
	}
	share := strings.Trim(cfg.String("share"), `/\`)
	if share == "" {
		return bad("请填写共享名")
	}
	if strings.ContainsAny(share, `/\:*?"<>|`) {
		return bad("共享名「%s」不正确", share)
	}
	user := cfg.String("username")
	if user == "" {
		user = "guest"
	}
	root := strings.Trim(strings.ReplaceAll(cfg.String("root"), `\`, "/"), "/")
	if root != "" {
		c, err := vfs.CleanPath("/" + root)
		if err != nil {
			return bad("根目录「%s」不正确", root)
		}
		root = strings.TrimPrefix(c, "/")
	}
	if deps.Dial == nil {
		return bad("缺少网络拨号器")
	}
	return &Storage{
		addr:   net.JoinHostPort(host, strconv.FormatInt(port, 10)),
		host:   host,
		share:  share,
		user:   user,
		pass:   cfg.Raw("password"),
		domain: cfg.String("domain"),
		base:   root,
		dial:   deps.Dial,
		log:    deps.Log,
	}, nil
}

// Storage 是一个 SMB 存储实例。
type Storage struct {
	addr   string
	host   string
	share  string
	user   string
	pass   string
	domain string
	base   string // 共享里的根目录（/ 分隔，"" 表示共享根目录）
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	log    vfs.Logger

	mu      sync.Mutex
	conn    net.Conn
	session *smb2.Session
	fs      *smb2.Share
	closed  bool
}

var (
	_ vfs.Storage = (*Storage)(nil)
	_ vfs.Mover   = (*Storage)(nil)
	_ vfs.Copier  = (*Storage)(nil)
	_ vfs.Quotaer = (*Storage)(nil)
	_ vfs.Tester  = (*Storage)(nil)
)

// 用到的 NTSTATUS（[MS-ERREF] 2.3.1）。
const (
	ntStatusLogonFailure       = 0xC000006D
	ntStatusWrongPassword      = 0xC000006A
	ntStatusAccountRestriction = 0xC000006E
	ntStatusPasswordExpired    = 0xC0000071
	ntStatusAccountDisabled    = 0xC0000072
	ntStatusAccountLockedOut   = 0xC0000234
	ntStatusBadNetworkName     = 0xC00000CC
	ntStatusDiskFull           = 0xC000007F
	ntStatusQuotaExceeded      = 0xC0000044
	ntStatusObjectNameInvalid  = 0xC0000033
	ntStatusDirNotEmpty        = 0xC0000101
	ntStatusNotADirectory      = 0xC0000103
	ntStatusFileIsADirectory   = 0xC00000BA
	ntStatusObjectNameExists   = 0xC0000035
	ntStatusSharingViolation   = 0xC0000043
	ntStatusAccessDenied       = 0xC0000022
)

func smbStatus(err error) uint32 {
	var re *smb2.ResponseError
	if errors.As(err, &re) {
		return re.Code
	}
	return 0
}

// connect 返回已挂载的共享，没有连接时建立。
func (s *Storage) connect(ctx context.Context) (*smb2.Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, vfs.Errorf("connect", "", vfs.ErrUnavailable, "存储已关闭")
	}
	if s.fs != nil {
		return s.fs, nil
	}
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := s.dial(dctx, "tcp", s.addr)
	if err != nil {
		var ve *vfs.Error
		if errors.As(err, &ve) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: ctx.Err()}
		}
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "无法连接 SMB 服务器 " + s.addr, Err: err}
	}
	d := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: s.user, Password: s.pass, Domain: s.domain}}
	sess, err := d.DialConn(dctx, conn, s.addr)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: ctx.Err()}
		}
		switch smbStatus(err) {
		case ntStatusLogonFailure, ntStatusWrongPassword:
			return nil, vfs.Errorf("connect", "", vfs.ErrAuthExpired, "用户名或密码不正确")
		case ntStatusAccountDisabled, ntStatusAccountLockedOut, ntStatusPasswordExpired, ntStatusAccountRestriction:
			return nil, vfs.Errorf("connect", "", vfs.ErrAuthExpired, "账号不可用（已停用、被锁定或密码已过期）")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, vfs.Errorf("connect", "", vfs.ErrAuthExpired, "用户名或密码不正确，或没有访问权限")
		}
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "SMB 握手失败", Err: err}
	}
	fsys, err := sess.WithContext(dctx).Mount(`\\` + s.host + `\` + s.share)
	if err != nil {
		_ = sess.Logoff()
		conn.Close()
		if ctx.Err() != nil {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: ctx.Err()}
		}
		if smbStatus(err) == ntStatusBadNetworkName || errors.Is(err, os.ErrNotExist) {
			return nil, vfs.Errorf("connect", "", vfs.ErrInvalidConfig, "共享「%s」不存在", s.share)
		}
		if smbStatus(err) == ntStatusAccessDenied || errors.Is(err, os.ErrPermission) {
			return nil, vfs.Errorf("connect", "", vfs.ErrPermission, "没有权限访问共享「%s」", s.share)
		}
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "挂载共享失败", Err: err}
	}
	s.conn, s.session, s.fs = conn, sess, fsys
	return fsys, nil
}

// drop 作废连接 fsys（断线后下次操作重连）。
func (s *Storage) drop(fsys *smb2.Share) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fs != fsys || s.fs == nil {
		return
	}
	s.conn.Close()
	s.conn, s.session, s.fs = nil, nil, nil
}

func isConnErr(err error) bool {
	if err == nil {
		return false
	}
	var te *smb2.TransportError
	var ne net.Error
	return errors.As(err, &te) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.As(err, &ne)
}

// with 执行一次操作；连接断开时作废连接，retry 为 true（幂等操作）时重连后再试一次。
func (s *Storage) with(ctx context.Context, retry bool, fn func(fsys *smb2.Share) error) error {
	for attempt := 0; ; attempt++ {
		fsys, err := s.connect(ctx)
		if err != nil {
			return err
		}
		err = fn(fsys.WithContext(ctx))
		if err != nil && ctx.Err() != nil {
			return &vfs.Error{Op: "smb", Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: ctx.Err()}
		}
		if err != nil && isConnErr(err) {
			s.drop(fsys)
			if retry && attempt == 0 {
				continue
			}
		}
		return err
	}
}

// name 把规范路径转成共享内的路径（go-smb2 会把 / 换成 \）。
func (s *Storage) name(p string) string {
	rel := strings.TrimPrefix(p, "/")
	switch {
	case s.base == "":
		return rel
	case rel == "":
		return s.base
	}
	return s.base + "/" + rel
}

// mapErr 把 SMB 错误归类到 vfs.Err*。
func mapErr(op, p string, err error) error {
	if err == nil {
		return nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		if ve.Path == "" && ve.Op != "connect" {
			ve.Path = p
		}
		return err
	}
	e := &vfs.Error{Op: op, Path: p, Err: err}
	switch st := smbStatus(err); {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		e.Kind, e.Message = vfs.ErrUnavailable, "操作已取消或超时"
	case errors.Is(err, fs.ErrNotExist):
		e.Kind, e.Message = vfs.ErrNotExist, "文件或目录不存在"
	case st == ntStatusObjectNameExists || errors.Is(err, fs.ErrExist):
		e.Kind, e.Message = vfs.ErrExist, "目标已存在"
	case st == ntStatusDiskFull || st == ntStatusQuotaExceeded:
		e.Kind, e.Message = vfs.ErrQuotaExceeded, "共享空间不足或超出配额"
	case st == ntStatusDirNotEmpty:
		e.Kind, e.Message = vfs.ErrNotEmpty, "目录不为空"
	case st == ntStatusNotADirectory || errors.Is(err, syscall.ENOTDIR):
		e.Kind, e.Message = vfs.ErrNotDir, "路径中有一段不是目录"
	case st == ntStatusFileIsADirectory:
		e.Kind, e.Message = vfs.ErrIsDir, "目标是目录"
	case st == ntStatusObjectNameInvalid:
		e.Kind, e.Message = vfs.ErrInvalidPath, "服务器不接受这个文件名"
	case st == ntStatusSharingViolation:
		e.Kind, e.Message = vfs.ErrConflict, "文件正被其他程序占用"
	case errors.Is(err, fs.ErrPermission) || st == ntStatusAccessDenied:
		e.Kind, e.Message = vfs.ErrPermission, "没有权限"
	case isConnErr(err):
		e.Kind, e.Message = vfs.ErrUnavailable, "与 SMB 服务器的连接断开"
	default:
		e.Kind, e.Message = vfs.ErrUnavailable, "SMB 操作失败"
	}
	return e
}

// Close 实现 vfs.Storage。
func (s *Storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.fs == nil {
		return nil
	}
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.fs.WithContext(c).Umount()
	_ = s.session.WithContext(c).Logoff()
	err := s.conn.Close()
	s.conn, s.session, s.fs = nil, nil, nil
	return err
}

func randHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
