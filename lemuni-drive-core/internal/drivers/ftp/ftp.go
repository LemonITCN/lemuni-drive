// Package ftp 是 FTP / FTPS 驱动（docs/drivers/ftp.md），基于 github.com/jlaffaye/ftp（ISC 许可），
// 连接管理改造自 Lemi（MIT，同作者）的备份目标 backup/target/ftp.go。
//
// 要点：
//   - 被动模式（EPSV，不支持时退回 PASV）；PASV 回复里的地址不信任，数据连接一律连控制连接的地址；
//   - 控制连接与数据连接都经 Deps.Dial 拨号（出站防护由引擎装好）：
//     tls=implicit 所有连接拨通后立即包 TLS；tls=explicit 控制连接由库发 AUTH TLS 升级，数据连接（PROT P）由这里包 TLS；
//     数据连接与控制连接共用 TLS 会话缓存，支持要求「数据连接复用 TLS 会话」的服务器（vsftpd require_ssl_reuse）；
//   - FTP 控制连接不能并发使用：维护一个连接池，每个操作独占一条连接，总连接数受「并发连接数」限制；
//     ctx 取消时直接关掉连接中断阻塞的读写；
//   - 写入先 STOR 到同目录临时名（.lemuni-part-*），核对大小后 RNFR/RNTO 改名，失败时删除临时文件；
//   - 密码不进日志与错误。
package ftp

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/textproto"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// tmpPrefix 是写入过程中的临时文件前缀，List 时隐藏。
const tmpPrefix = ".lemuni-part-"

const (
	tlsNone     = "none"
	tlsExplicit = "explicit"
	tlsImplicit = "implicit"

	defaultConns = 4
	maxConns     = 16
	idleCheck    = 30 * time.Second // 空闲超过这个时长的连接，复用前先 NOOP 确认还活着
	dialTimeout  = 30 * time.Second
)

func init() { vfs.Register(driver{}) }

type driver struct{}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID:      "ftp",
		Name:    "FTP / FTPS",
		NameEN:  "FTP / FTPS",
		Group:   "protocol",
		Network: true,
		Icon:    "ftp",
		Fields: []vfs.Field{
			{Key: "host", Label: "主机", LabelEN: "Host", Type: "text", Required: true, Endpoint: true, Placeholder: "ftp.example.com",
				Help:   "FTP 服务器的域名或 IP，例如 ftp.example.com、192.168.1.10。只填主机，不要带 ftp:// 与路径（路径填在「根目录」）。",
				HelpEN: "Domain name or IP of the FTP server, for example ftp.example.com or 192.168.1.10. Host only, without ftp:// or a path (put the path in Root folder)."},
			{Key: "port", Label: "端口", LabelEN: "Port", Type: "number", Endpoint: true, Placeholder: "21",
				Help: "留空时普通 FTP 与显式加密用 21，隐式加密用 990。", HelpEN: "Leave empty for the default: 21 for plain FTP and explicit TLS, 990 for implicit TLS."},
			{Key: "tls", Label: "加密", LabelEN: "Encryption", Type: "select", Default: tlsExplicit, Endpoint: true,
				Options: []vfs.Option{
					{Value: tlsExplicit, Label: "显式 TLS（FTPES，推荐）", LabelEN: "Explicit TLS (FTPES, recommended)"},
					{Value: tlsImplicit, Label: "隐式 TLS（FTPS，端口 990）", LabelEN: "Implicit TLS (FTPS, port 990)"},
					{Value: tlsNone, Label: "不加密（密码与数据明文传输）", LabelEN: "None (plain text)"},
				},
				Help: "显式 TLS：先连普通 FTP 端口再升级加密（AUTH TLS），大多数服务器支持，推荐。隐式 TLS：一连上就加密，通常在 990 端口，少数老服务器用。" +
					"不加密：密码和文件内容都以明文经过网络，只建议在可信的局域网里使用。",
				HelpEN: "Explicit TLS connects to the normal FTP port and upgrades with AUTH TLS (recommended, widely supported). Implicit TLS encrypts from the start, usually on port 990. " +
					"None sends the password and data in plain text; use it only on a trusted LAN."},
			{Key: "username", Label: "用户名", LabelEN: "Username", Type: "text", Default: "anonymous",
				Help: "FTP 账号名，由服务器管理员或主机商提供。匿名登录填 anonymous。", HelpEN: "FTP account name from the server admin or hosting provider. Use anonymous for anonymous login."},
			{Key: "password", Label: "密码", LabelEN: "Password", Type: "password", Secret: true,
				Help: "FTP 账号的密码。匿名登录留空或按服务器要求填邮箱。", HelpEN: "Password of the FTP account. For anonymous login leave empty or enter an email address if the server asks."},
			{Key: "root", Label: "根目录", LabelEN: "Root folder", Type: "text", Placeholder: "/data",
				Help:   "服务器上作为存储根的目录。留空表示登录后的默认目录；相对路径按默认目录解析。",
				HelpEN: "Folder on the server used as the storage root. Empty means the login directory; relative paths start there."},
			{Key: "insecure_skip_verify", Label: "不校验证书", LabelEN: "Skip certificate check", Type: "bool", Default: false, Advanced: true, Endpoint: true,
				Help:   "服务器用自签名证书时打开。打开后无法防止中间人冒充服务器，只在可信网络里使用。",
				HelpEN: "Turn on for servers with self-signed certificates. It disables protection against server impersonation; use only on trusted networks."},
			{Key: "connections", Label: "并发连接数", LabelEN: "Connections", Type: "number", Default: defaultConns, Advanced: true,
				Help:   "同时打开的 FTP 连接数上限（1-16）。FTP 一条连接同一时间只能做一件事；服务器限制了单个 IP 的连接数时调小。",
				HelpEN: "Maximum simultaneous FTP connections (1-16). An FTP connection does one thing at a time; lower it if the server limits connections per IP."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{NameMaxLen: 255}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	bad := func(format string, args ...any) (vfs.Storage, error) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	host := cfg.String("host")
	if host == "" {
		return bad("请填写 FTP 服务器地址")
	}
	if strings.ContainsAny(host, "/ \t\\@") {
		return bad("主机只填域名或 IP，不要带协议和路径")
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	mode := strings.ToLower(cfg.String("tls"))
	if mode == "" {
		mode = tlsExplicit
	}
	if mode != tlsNone && mode != tlsExplicit && mode != tlsImplicit {
		return bad("加密方式只能是 none、explicit 或 implicit")
	}
	port := cfg.Int("port", 0)
	if port == 0 {
		port = 21
		if mode == tlsImplicit {
			port = 990
		}
	}
	if port <= 0 || port > 65535 {
		return bad("端口必须在 1-65535 之间")
	}
	user := cfg.String("username")
	if user == "" {
		user = "anonymous"
	}
	pass := cfg.Raw("password")
	if strings.ContainsAny(user+pass, "\r\n") {
		return bad("用户名和密码不能包含换行")
	}
	root := strings.TrimSpace(cfg.String("root"))
	if strings.ContainsAny(root, "\r\n\x00") {
		return bad("根目录不正确")
	}
	if deps.Dial == nil {
		return bad("缺少网络拨号器")
	}
	n := int(cfg.Int("connections", defaultConns))
	if n < 1 {
		n = 1
	}
	if n > maxConns {
		n = maxConns
	}
	s := &Storage{
		addr:  net.JoinHostPort(host, strconv.FormatInt(port, 10)),
		user:  user,
		pass:  pass,
		mode:  mode,
		root:  root,
		dial:  deps.Dial,
		log:   deps.Log,
		slots: make(chan struct{}, n),
	}
	if mode != tlsNone {
		s.tlsCfg = &tls.Config{
			ServerName:         host,
			InsecureSkipVerify: cfg.Bool("insecure_skip_verify", false),
			ClientSessionCache: tls.NewLRUClientSessionCache(16),
			MinVersion:         tls.VersionTLS12,
		}
	}
	return s, nil
}

// Storage 是一个 FTP 存储实例。
type Storage struct {
	addr   string
	user   string
	pass   string
	mode   string
	tlsCfg *tls.Config
	root   string
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	log    vfs.Logger

	slots chan struct{} // 总连接数上限（含池里空闲的）

	mu     sync.Mutex
	base   string // 解析后的绝对根目录（第一次连接后确定）
	idle   []*conn
	closed bool
	noMLST bool // 服务器不支持 MLST，查询改用 CWD / SIZE / MDTM
}

var (
	_ vfs.Storage = (*Storage)(nil)
	_ vfs.Mover   = (*Storage)(nil)
	_ vfs.Tester  = (*Storage)(nil)
)

// conn 是一条已登录的连接，以及它拨出的网络连接（ctx 取消时一起关掉）。
type conn struct {
	sc       *ftp.ServerConn
	mu       sync.Mutex
	conns    []net.Conn
	dead     bool
	lastUsed time.Time
}

func (c *conn) track(nc net.Conn) {
	c.mu.Lock()
	c.conns = append(c.conns, nc)
	// 只保留还可能在用的：控制连接 + 最近一条数据连接
	if len(c.conns) > 2 {
		c.conns = append(c.conns[:1], c.conns[len(c.conns)-1])
	}
	c.mu.Unlock()
}

// kill 强行关掉所有网络连接，中断阻塞的读写；之后这条连接不再复用。
func (c *conn) kill() {
	c.mu.Lock()
	c.dead = true
	conns := c.conns
	c.mu.Unlock()
	for _, nc := range conns {
		nc.Close()
	}
}

func (c *conn) isDead() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dead
}

func (c *conn) quit() {
	done := make(chan struct{})
	go func() {
		_ = c.sc.Quit()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		c.kill()
	}
}

// dialConn 新建一条连接并登录。
func (s *Storage) dialConn(ctx context.Context) (*conn, error) {
	fc := &conn{}
	first := true
	var fmu sync.Mutex
	dialFn := func(network, addr string) (net.Conn, error) {
		fmu.Lock()
		isControl := first
		first = false
		fmu.Unlock()
		// 数据连接的拨号不跟随操作的 ctx（操作取消由 kill 负责），只限制拨号时长
		base := context.Background()
		if isControl {
			base = ctx
		}
		dctx, cancel := context.WithTimeout(base, dialTimeout)
		defer cancel()
		nc, err := s.dial(dctx, network, addr)
		if err != nil {
			return nil, err
		}
		if s.tlsCfg != nil && (s.mode == tlsImplicit || !isControl) {
			nc = tls.Client(nc, s.tlsCfg)
		}
		fc.track(nc)
		return nc, nil
	}
	opts := []ftp.DialOption{
		ftp.DialWithDialFunc(dialFn),
		ftp.DialWithShutTimeout(30 * time.Second),
	}
	switch s.mode {
	case tlsExplicit:
		opts = append(opts, ftp.DialWithExplicitTLS(s.tlsCfg))
	case tlsImplicit:
		opts = append(opts, ftp.DialWithTLS(s.tlsCfg))
	}
	type result struct {
		sc  *ftp.ServerConn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		sc, err := ftp.Dial(s.addr, opts...)
		if err == nil {
			if err = sc.Login(s.user, s.pass); err != nil {
				_ = sc.Quit()
				sc = nil
			}
		}
		ch <- result{sc, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-ctx.Done():
		fc.kill()
		<-ch
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: ctx.Err()}
	}
	if res.err != nil {
		fc.kill()
		return nil, s.connErr(ctx, res.err)
	}
	fc.sc = res.sc
	fc.lastUsed = time.Now()
	if err := s.resolveBase(fc); err != nil {
		fc.quit()
		return nil, err
	}
	return fc, nil
}

func (s *Storage) connErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: ctx.Err()}
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return err // 出站防护拒绝等
	}
	var te *textproto.Error
	if errors.As(err, &te) {
		switch te.Code {
		case ftp.StatusNotLoggedIn:
			return vfs.Errorf("connect", "", vfs.ErrAuthExpired, "用户名或密码不正确")
		case ftp.StatusNotAvailable:
			return vfs.Errorf("connect", "", vfs.ErrUnavailable, "服务器暂时不可用（421），可能是连接数已满")
		}
		if s.mode == tlsExplicit && (te.Code == ftp.StatusCommandNotImplemented || te.Code == ftp.StatusBadCommand ||
			te.Code == ftp.StatusNotImplemented || te.Code == ftp.StatusBadArguments) {
			return vfs.Errorf("connect", "", vfs.ErrInvalidConfig, "服务器不支持 AUTH TLS（显式加密），请换成隐式加密或不加密")
		}
		return vfs.Errorf("connect", "", vfs.ErrUnavailable, "连接 FTP 失败：服务器返回 %d %s", te.Code, clip(te.Msg))
	}
	var ce *tls.CertificateVerificationError
	if errors.As(err, &ce) || strings.Contains(err.Error(), "x509:") {
		return vfs.Errorf("connect", "", vfs.ErrPermission, "服务器证书校验失败（自签名或域名不符）。确认服务器可信后可在高级设置里打开「不校验证书」")
	}
	return &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "无法连接 FTP 服务器 " + s.addr, Err: err}
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// resolveBase 第一次连接后确定绝对根目录（相对路径相对登录后的默认目录）。
func (s *Storage) resolveBase(fc *conn) error {
	s.mu.Lock()
	done := s.base != ""
	s.mu.Unlock()
	if done {
		return nil
	}
	base := s.root
	if !strings.HasPrefix(base, "/") {
		pwd, err := fc.sc.CurrentDir()
		if err != nil || !strings.HasPrefix(pwd, "/") {
			pwd = "/"
		}
		base = path.Join(pwd, base)
	}
	s.mu.Lock()
	if s.base == "" {
		s.base = path.Clean(base)
	}
	s.mu.Unlock()
	return nil
}

// abs 把规范路径映射到服务器上的绝对路径（调用前必须已连接）。
func (s *Storage) abs(p string) string {
	s.mu.Lock()
	base := s.base
	s.mu.Unlock()
	if p == "/" {
		return base
	}
	return path.Join(base, p)
}

// get 取一条可用的连接（池里的或新拨的），占用一个连接名额。
func (s *Storage) get(ctx context.Context) (*conn, error) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "等待空闲连接时已取消或超时", Err: ctx.Err()}
	}
	fc, err := s.getSlot(ctx)
	if err != nil {
		<-s.slots
	}
	return fc, err
}

func (s *Storage) getSlot(ctx context.Context) (*conn, error) {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, vfs.Errorf("connect", "", vfs.ErrUnavailable, "存储已关闭")
		}
		var fc *conn
		if n := len(s.idle); n > 0 {
			fc = s.idle[n-1]
			s.idle = s.idle[:n-1]
		}
		s.mu.Unlock()
		if fc == nil {
			return s.dialConn(ctx)
		}
		if time.Since(fc.lastUsed) < idleCheck {
			return fc, nil
		}
		// 空闲太久，服务器可能已经断开：NOOP 确认一下
		stop := context.AfterFunc(ctx, fc.kill)
		err := fc.sc.NoOp()
		stop()
		if err == nil {
			return fc, nil
		}
		fc.kill()
		if ctx.Err() != nil {
			return nil, &vfs.Error{Op: "connect", Kind: vfs.ErrUnavailable, Message: "连接已取消或超时", Err: ctx.Err()}
		}
	}
}

// release 把连接放回池里（坏掉的直接断开），释放连接名额。
func (s *Storage) release(fc *conn) {
	defer func() { <-s.slots }()
	if fc.isDead() {
		fc.kill()
		return
	}
	fc.lastUsed = time.Now()
	s.mu.Lock()
	if !s.closed {
		s.idle = append(s.idle, fc)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	go fc.quit()
}

var errConnLost = errors.New("与 FTP 服务器的连接已断开")

// isConnErr 判断错误是否意味着连接已经不能用了（网络错误、421 服务关闭）。
func isConnErr(err error) bool {
	if err == nil {
		return false
	}
	var te *textproto.Error
	if errors.As(err, &te) {
		return te.Code == ftp.StatusNotAvailable
	}
	if errors.Is(err, errConnLost) {
		return true
	}
	var pe textproto.ProtocolError
	if errors.As(err, &pe) {
		return true
	}
	var ne net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.As(err, &ne)
}

// with 用一条连接执行 fn；ctx 取消时关掉连接中断阻塞调用。连接断开时作废这条连接，retry 为 true（幂等操作）时
// 换一条新连接再试一次。
func (s *Storage) with(ctx context.Context, retry bool, fn func(fc *conn) error) error {
	for attempt := 0; ; attempt++ {
		fc, err := s.get(ctx)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, fc.kill)
		err = fn(fc)
		if !stop() || ctx.Err() != nil {
			fc.kill()
			s.release(fc)
			if err != nil {
				return &vfs.Error{Op: "ftp", Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: ctx.Err()}
			}
			return nil
		}
		if isConnErr(err) {
			fc.kill()
			s.release(fc)
			if retry && attempt == 0 {
				continue
			}
			return err
		}
		s.release(fc)
		return err
	}
}

// Close 实现 vfs.Storage。
func (s *Storage) Close() error {
	s.mu.Lock()
	s.closed = true
	idle := s.idle
	s.idle = nil
	s.mu.Unlock()
	for _, fc := range idle {
		fc.quit()
	}
	return nil
}

func randHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
