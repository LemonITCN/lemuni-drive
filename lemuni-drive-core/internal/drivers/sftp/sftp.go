// Package sftp 是 SFTP 驱动（SSH 文件传输协议），基于 github.com/pkg/sftp 与 golang.org/x/crypto/ssh。
//
// 安全要点：
//   - 主机指纹「首次信任后固定」：第一次连接时记录服务器公钥的 SHA256 指纹并通过 Deps.SaveConfig 写回配置，
//     保存成功后才继续使用这条连接；之后指纹不一致一律拒绝（ErrPermission），防止中间人冒充服务器；
//   - 只通过 Deps.Dial 建立 TCP 连接（出站防护由引擎装好）；
//   - 密码、私钥、私钥密码不进日志与错误。
//
// 写入先写同目录临时文件（.lemuni-part-*），写完再改名，失败时删除临时文件。
package sftp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// tmpPrefix 是写入过程中的临时文件前缀，List 时隐藏。
const tmpPrefix = ".lemuni-part-"

const (
	keyFingerprint   = "host_key_fingerprint"
	defaultConns     = 2
	maxConns         = 8
	handshakeTimeout = 30 * time.Second
	keepaliveEvery   = 30 * time.Second
)

func init() { vfs.Register(driver{}) }

type driver struct{}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID:      "sftp",
		Name:    "SFTP",
		NameEN:  "SFTP",
		Group:   "protocol",
		Network: true,
		Icon:    "sftp",
		Fields: []vfs.Field{
			{Key: "host", Label: "主机", LabelEN: "Host", Type: "text", Required: true, Endpoint: true, Placeholder: "example.com",
				Help:   "SSH 服务器的域名或 IP 地址，不带 sftp:// 前缀与路径，例如 nas.example.com、192.168.1.10。",
				HelpEN: "Domain name or IP address of the SSH server, without sftp:// or a path, for example nas.example.com or 192.168.1.10."},
			{Key: "port", Label: "端口", LabelEN: "Port", Type: "number", Default: 22, Endpoint: true,
				Help:   "SSH 端口，默认 22。服务器改过 SSH 端口时填改后的端口。",
				HelpEN: "SSH port, 22 by default. Change it only if the server uses another SSH port."},
			{Key: "username", Label: "用户名", LabelEN: "Username", Type: "text", Required: true,
				Help:   "登录服务器的系统账号名（与 ssh 用户名@主机 里的用户名相同）。只能访问这个账号有权限的文件。",
				HelpEN: "System account used to sign in (the user in ssh user@host). Only files this account can access are available."},
			{
				Key: "password", Label: "密码", LabelEN: "Password", Type: "password", Secret: true,
				Help:   "账号的登录密码。密码与私钥至少填一项；都填时先尝试私钥。",
				HelpEN: "Password of the account. Fill in a password and/or a private key; the key is tried first.",
			},
			{
				Key: "private_key", Label: "私钥", LabelEN: "Private key", Type: "textarea", Secret: true,
				Placeholder: "-----BEGIN OPENSSH PRIVATE KEY-----",
				Help:        "OpenSSH / PEM 格式私钥的完整内容（不是文件路径）。",
				HelpEN:      "Full content of an OpenSSH or PEM private key (not a file path).",
			},
			{Key: "passphrase", Label: "私钥密码", LabelEN: "Key passphrase", Type: "password", Secret: true,
				Help:   "私钥设置了保护密码（passphrase）时填写；私钥没有加密或没填私钥时留空。",
				HelpEN: "Passphrase of the private key, if it is encrypted. Leave empty for an unencrypted key or when no key is given."},
			{
				Key: "root", Label: "根目录", LabelEN: "Root folder", Type: "text", Placeholder: "/home/user/data",
				Help:   "服务器上作为存储根的目录。留空表示登录后的默认目录（通常是用户主目录）；相对路径按默认目录解析。",
				HelpEN: "Folder on the server used as the storage root. Empty means the login directory (usually home); relative paths start there.",
			},
			{
				Key: keyFingerprint, Label: "主机指纹", LabelEN: "Host key fingerprint", Type: "text",
				Placeholder: "SHA256:...",
				Help:        "服务器公钥的 SHA256 指纹。留空时第一次连接会自动记录，之后指纹变化将拒绝连接（防止中间人攻击）。可以在服务器上运行 ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub 核对。服务器确实换了密钥（例如重装系统）时清空此项再连接。",
				HelpEN:      "SHA256 fingerprint of the server key. Recorded on first connect and enforced afterwards. Clear it only if the server key really changed.",
			},
			{
				Key: "connections", Label: "并发连接数", LabelEN: "Connections", Type: "number", Default: defaultConns, Advanced: true,
				Help:   "与服务器保持的 SSH 连接数（1-8）。每条连接内部已经支持并发请求，一般不需要调大。",
				HelpEN: "Number of SSH connections kept open (1-8). Each one already carries concurrent requests; rarely needs raising.",
			},
			{
				Key: "server_hash", Label: "服务端计算哈希", LabelEN: "Server-side hashing", Type: "bool", Default: true, Advanced: true,
				Help:   "允许通过 SSH 在服务器上执行 sha256sum / sha1sum / md5sum 计算哈希，省去下载。账号只允许 SFTP 时自动退回下载计算。",
				HelpEN: "Run sha256sum / sha1sum / md5sum over SSH to hash files without downloading. Falls back to downloading for SFTP-only accounts.",
			},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{NameMaxLen: 255, DirMtime: true}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if err := cfg.Require("host", "username"); err != nil {
		return nil, err
	}
	host := cfg.String("host")
	if strings.ContainsAny(host, "/ \t") {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "主机只填域名或 IP，不要带协议和路径")
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	port := cfg.Int("port", 22)
	if port <= 0 || port > 65535 {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "端口必须在 1-65535 之间")
	}
	if deps.Dial == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少网络拨号器")
	}
	s := &Storage{
		addr:       net.JoinHostPort(host, strconv.FormatInt(port, 10)),
		user:       cfg.String("username"),
		root:       cfg.String("root"),
		dial:       deps.Dial,
		save:       deps.SaveConfig,
		log:        deps.Log,
		serverHash: cfg.Bool("server_hash", true),
	}
	if fp := cfg.String(keyFingerprint); fp != "" {
		n, ok := normalizeFP(fp)
		if !ok {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "主机指纹格式不正确，应为 SHA256:开头的指纹")
		}
		s.pinned = n
	}
	pass := cfg.Raw("password")
	if key := strings.TrimSpace(cfg.Raw("private_key")); key != "" {
		var signer ssh.Signer
		var err error
		if pp := cfg.Raw("passphrase"); pp != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(pp))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(key))
		}
		if err != nil {
			var pm *ssh.PassphraseMissingError
			if errors.As(err, &pm) {
				return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "私钥有密码保护，请填写私钥密码")
			}
			if strings.Contains(err.Error(), "decryption password incorrect") {
				return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "私钥密码不正确")
			}
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "无法解析私钥，请粘贴 OpenSSH 或 PEM 格式的完整私钥内容")
		}
		s.auth = append(s.auth, ssh.PublicKeys(signer))
	}
	if pass != "" {
		s.auth = append(s.auth, ssh.Password(pass), ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			ans := make([]string, len(questions))
			for i := range questions {
				if !echos[i] {
					ans[i] = pass
				}
			}
			return ans, nil
		}))
	}
	if len(s.auth) == 0 {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "密码与私钥至少填一项")
	}
	n := int(cfg.Int("connections", defaultConns))
	if n < 1 {
		n = 1
	}
	if n > maxConns {
		n = maxConns
	}
	s.slots = make([]slot, n)
	return s, nil
}

// normalizeFP 把用户输入的指纹规范为 "SHA256:<无填充 base64>"。
func normalizeFP(fp string) (string, bool) {
	fp = strings.TrimSpace(fp)
	if i := strings.IndexByte(fp, ':'); i >= 0 {
		if !strings.EqualFold(fp[:i], "SHA256") {
			return "", false
		}
		fp = fp[i+1:]
	}
	fp = strings.TrimRight(fp, "=")
	b, err := base64.RawStdEncoding.DecodeString(fp)
	if err != nil || len(b) != 32 {
		return "", false
	}
	return "SHA256:" + fp, true
}

// Storage 是一个 SFTP 存储实例。
type Storage struct {
	addr       string
	user       string
	root       string
	auth       []ssh.AuthMethod
	dial       func(ctx context.Context, network, addr string) (net.Conn, error)
	save       func(ctx context.Context, changed map[string]any) error
	log        vfs.Logger
	serverHash bool

	fpMu   sync.Mutex
	pinned string // 已固定的指纹（规范形式）

	rootOnce sync.Mutex
	rootAbs  string

	slots  []slot
	next   atomic.Uint32
	closed atomic.Bool

	execBroken atomic.Bool
}

type slot struct {
	mu sync.Mutex
	c  *conn
}

type conn struct {
	ssh     *ssh.Client
	sc      *sftp.Client
	dead    atomic.Bool
	posix   bool
	statvfs bool
	done    chan struct{}
}

func (c *conn) close() {
	if c.dead.CompareAndSwap(false, true) {
		close(c.done)
	}
	c.sc.Close()
	c.ssh.Close()
}

var (
	_ vfs.Storage = (*Storage)(nil)
	_ vfs.Mover   = (*Storage)(nil)
	_ vfs.Hasher  = (*Storage)(nil)
	_ vfs.Quotaer = (*Storage)(nil)
	_ vfs.Tester  = (*Storage)(nil)
)

// Close 实现 vfs.Storage。
func (s *Storage) Close() error {
	s.closed.Store(true)
	for i := range s.slots {
		sl := &s.slots[i]
		sl.mu.Lock()
		if sl.c != nil {
			sl.c.close()
			sl.c = nil
		}
		sl.mu.Unlock()
	}
	return nil
}

// get 取一条可用连接，断开的自动重连。
func (s *Storage) get(ctx context.Context) (*conn, error) {
	if s.closed.Load() {
		return nil, vfs.Errorf("connect", "", vfs.ErrUnavailable, "存储已关闭")
	}
	i := int(s.next.Add(1)) % len(s.slots)
	sl := &s.slots[i]
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.c != nil && !sl.c.dead.Load() {
		return sl.c, nil
	}
	if sl.c != nil {
		sl.c.close()
		sl.c = nil
	}
	c, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	sl.c = c
	return c, nil
}

// hostKeyMismatch 是主机指纹不一致。
type hostKeyMismatch struct{ want, got string }

func (h *hostKeyMismatch) Error() string { return "host key mismatch" }

func (s *Storage) connect(ctx context.Context) (*conn, error) {
	nc, err := s.dial(ctx, "tcp", s.addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: err}
		}
		var ve *vfs.Error
		if errors.As(err, &ve) {
			return nil, err
		}
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "无法连接 SFTP 服务器 " + s.addr, Err: err}
	}
	deadline := time.Now().Add(handshakeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = nc.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = nc.SetDeadline(time.Unix(1, 0)) })

	s.fpMu.Lock()
	pinned := s.pinned
	s.fpMu.Unlock()
	var seen string
	var mismatch *hostKeyMismatch
	cfg := &ssh.ClientConfig{
		User: s.user,
		Auth: s.auth,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			seen = fp
			if pinned != "" && fp != pinned {
				mismatch = &hostKeyMismatch{want: pinned, got: fp}
				return mismatch
			}
			return nil
		},
		Timeout: handshakeTimeout,
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(nc, s.addr, cfg)
	stopped := stop()
	if err != nil {
		nc.Close()
		if mismatch != nil {
			return nil, vfs.Errorf("connect", "", vfs.ErrPermission,
				"服务器主机指纹与已保存的不一致（已保存 %s，实际 %s）。可能是服务器重装了系统或更换了密钥，也可能有人在冒充服务器（中间人攻击）。请向服务器管理员核实，确认无误后清空「主机指纹」再连接", mismatch.want, mismatch.got)
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrAuthExpired, Message: "用户名、密码或私钥不正确", Err: errors.New("ssh authentication failed")}
		}
		if !stopped || ctx.Err() != nil {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时"}
		}
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "SSH 握手失败", Err: err}
	}
	_ = nc.SetDeadline(time.Time{})
	client := ssh.NewClient(sshConn, chans, reqs)

	// 首次连接：先把指纹写回配置，成功后才使用这条连接。
	if pinned == "" {
		if err := s.pinFingerprint(ctx, seen); err != nil {
			client.Close()
			return nil, err
		}
	}

	sc, err := sftp.NewClient(client, sftp.UseConcurrentWrites(true), sftp.MaxConcurrentRequestsPerFile(64))
	if err != nil {
		client.Close()
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "服务器没有启用 SFTP 子系统", Err: err}
	}
	c := &conn{ssh: client, sc: sc, done: make(chan struct{})}
	_, c.posix = sc.HasExtension("posix-rename@openssh.com")
	_, c.statvfs = sc.HasExtension("statvfs@openssh.com")
	if err := s.resolveRoot(sc); err != nil {
		c.close()
		return nil, err
	}
	go func() {
		_ = client.Wait()
		c.close()
	}()
	go s.keepalive(c)
	return c, nil
}

func (s *Storage) pinFingerprint(ctx context.Context, fp string) error {
	s.fpMu.Lock()
	defer s.fpMu.Unlock()
	if s.pinned != "" {
		if s.pinned != fp {
			return vfs.Errorf("connect", "", vfs.ErrPermission, "服务器主机指纹在首次连接期间发生变化（%s / %s），已拒绝", s.pinned, fp)
		}
		return nil
	}
	if s.save != nil {
		if err := s.save(ctx, map[string]any{keyFingerprint: fp}); err != nil {
			return &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "无法保存服务器主机指纹", Err: err}
		}
	}
	s.pinned = fp
	if s.log != nil {
		s.log.Info("SFTP 首次连接，已记录服务器主机指纹", "addr", s.addr, "fingerprint", fp)
	}
	return nil
}

func (s *Storage) resolveRoot(sc *sftp.Client) error {
	s.rootOnce.Lock()
	defer s.rootOnce.Unlock()
	if s.rootAbs != "" {
		return nil
	}
	r := s.root
	if r == "" || !strings.HasPrefix(r, "/") {
		wd, err := sc.Getwd()
		if err != nil || wd == "" {
			if r == "" {
				r = "."
			}
			// 拿不到登录目录时退回相对路径（服务器按自己的工作目录解析）
			if real, err2 := sc.RealPath(r); err2 == nil && strings.HasPrefix(real, "/") {
				s.rootAbs = path.Clean(real)
				return nil
			}
			return vfs.Errorf("connect", "", vfs.ErrInvalidConfig, "无法确定服务器上的根目录，请填写绝对路径")
		}
		r = path.Join(wd, r)
	}
	s.rootAbs = path.Clean(r)
	return nil
}

// keepalive 定期发送 keepalive@openssh.com，发现连接失效就标记为断开，下次使用时重连。
func (s *Storage) keepalive(c *conn) {
	t := time.NewTicker(keepaliveEvery)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
		}
		res := make(chan error, 1)
		go func() {
			_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
			res <- err
		}()
		select {
		case err := <-res:
			if err != nil {
				c.close()
				return
			}
		case <-time.After(15 * time.Second):
			c.close()
			return
		case <-c.done:
			return
		}
	}
}

// abs 把规范路径映射到服务器上的绝对路径（调用前必须已连接）。
func (s *Storage) abs(p string) string {
	s.rootOnce.Lock()
	r := s.rootAbs
	s.rootOnce.Unlock()
	if p == "/" {
		return r
	}
	return path.Join(r, p)
}

func randHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
