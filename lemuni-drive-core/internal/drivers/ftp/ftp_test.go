package ftp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// testServer 是测试用的最小 FTP 服务器（改造自 Lemi 的 ftpTestServer），文件放在内存存储 memfs 里，
// 这样各平台（包括不允许 ? " 与结尾点号的 Windows）行为一致。
// 支持 USER/PASS/FEAT/AUTH TLS/PBSZ/PROT/TYPE/OPTS/NOOP/PWD/CWD/EPSV/PASV/REST/STOR/RETR/LIST/MLSD/MLST/
// SIZE/MDTM/MFMT/DELE/RNFR/RNTO/MKD/RMD/QUIT。
type testServer struct {
	t           *testing.T
	ln          net.Listener
	fs          *memfs.FS
	user, pass  string
	mlst        bool        // 声明并支持 MLST/MLSD
	tlsCfg      *tls.Config // 非空时支持加密
	implicit    bool        // 隐式 TLS
	noOverwrite bool        // RNTO 不覆盖已存在的文件（像 IIS）
	stors       atomic.Int64
	dataTLS     atomic.Int64
	logins      atomic.Int64
	wg          sync.WaitGroup
}

func startServer(t *testing.T, s *testServer) *testServer {
	t.Helper()
	s.t = t
	s.fs = memfs.New()
	if s.user == "" {
		s.user, s.pass = "bob", "ftp 密码"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.ln = ln
	t.Cleanup(func() {
		ln.Close()
		s.wg.Wait()
	})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if s.implicit {
				c = tls.Server(c, s.tlsCfg)
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.serve(c)
			}()
		}
	}()
	return s
}

func (s *testServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

type session struct {
	s        *testServer
	conn     net.Conn
	r        *bufio.Reader
	cwd      string
	userOK   bool
	loggedIn bool
	prot     bool
	pasv     net.Listener
	rnfr     string
	rest     int64
}

func (ss *session) reply(format string, args ...any) {
	fmt.Fprintf(ss.conn, format+"\r\n", args...)
}

// resolve 把 FTP 路径（绝对或相对 cwd）转成 memfs 路径；不合法返回空串。
func (ss *session) resolve(arg string) string {
	p := arg
	if !strings.HasPrefix(p, "/") {
		p = path.Join(ss.cwd, p)
	}
	c, err := vfs.CleanPath(path.Clean(p))
	if err != nil {
		return ""
	}
	return c
}

func (s *testServer) serve(c net.Conn) {
	ss := &session{s: s, conn: c, r: bufio.NewReader(c), cwd: "/"}
	defer func() {
		ss.conn.Close()
		if ss.pasv != nil {
			ss.pasv.Close()
		}
	}()
	ss.reply("220 LemuniDrive test FTP ready")
	for {
		_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
		line, err := ss.r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd, arg, _ := strings.Cut(line, " ")
		cmd = strings.ToUpper(cmd)
		if !ss.loggedIn {
			switch cmd {
			case "USER", "PASS", "AUTH", "FEAT", "QUIT", "PBSZ", "PROT":
			default:
				ss.reply("530 Please login with USER and PASS")
				continue
			}
		}
		if ss.handle(cmd, arg) {
			return
		}
	}
}

func (ss *session) openData() (net.Conn, error) {
	if ss.pasv == nil {
		return nil, errors.New("no pasv")
	}
	_ = ss.pasv.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	c, err := ss.pasv.Accept()
	ss.pasv.Close()
	ss.pasv = nil
	if err != nil {
		return nil, err
	}
	if ss.prot {
		ss.s.dataTLS.Add(1)
		return tls.Server(c, ss.s.tlsCfg), nil
	}
	return c, nil
}

func (ss *session) dropData() {
	if ss.pasv != nil {
		ss.pasv.Close()
		ss.pasv = nil
	}
}

func facts(e vfs.Entry) string {
	typ := "file"
	if e.IsDir {
		typ = "dir"
	}
	return fmt.Sprintf("type=%s;size=%d;modify=%s;", typ, e.Size, e.ModTime.UTC().Format("20060102150405"))
}

// handle 处理一条命令，返回 true 表示结束会话。
func (ss *session) handle(cmd, arg string) bool {
	s := ss.s
	ctx := context.Background()
	switch cmd {
	case "USER":
		ss.userOK = arg == s.user
		ss.reply("331 Password required")
	case "PASS":
		if ss.userOK && arg == s.pass {
			ss.loggedIn = true
			s.logins.Add(1)
			ss.reply("230 Logged in")
		} else {
			ss.reply("530 Login incorrect")
		}
	case "FEAT":
		var b strings.Builder
		b.WriteString("211-Features:\r\n EPSV\r\n PASV\r\n SIZE\r\n MDTM\r\n MFMT\r\n REST STREAM\r\n UTF8\r\n")
		if s.mlst {
			b.WriteString(" MLST type*;size*;modify*;\r\n")
		}
		if s.tlsCfg != nil {
			b.WriteString(" AUTH TLS\r\n PBSZ\r\n PROT\r\n")
		}
		b.WriteString("211 End")
		ss.reply("%s", b.String())
	case "AUTH":
		if s.tlsCfg == nil || s.implicit {
			ss.reply("502 Not implemented")
			return false
		}
		ss.reply("234 Proceed with negotiation")
		tc := tls.Server(ss.conn, s.tlsCfg)
		if err := tc.Handshake(); err != nil {
			return true
		}
		ss.conn = tc
		ss.r = bufio.NewReader(tc)
	case "PBSZ":
		ss.reply("200 PBSZ=0")
	case "PROT":
		ss.prot = strings.EqualFold(arg, "P")
		ss.reply("200 Protection level set")
	case "TYPE", "OPTS":
		ss.reply("200 OK")
	case "NOOP":
		ss.reply("200 NOOP ok")
	case "PWD":
		ss.reply("257 \"%s\" is the current directory", ss.cwd)
	case "CWD":
		p := ss.resolve(arg)
		if e, err := s.fs.Stat(ctx, p); p != "" && err == nil && e.IsDir {
			ss.cwd = p
			ss.reply("250 Directory changed")
		} else {
			ss.reply("550 Failed to change directory")
		}
	case "EPSV", "PASV":
		ss.dropData()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			ss.reply("425 Cannot open passive connection")
			return false
		}
		ss.pasv = ln
		p := ln.Addr().(*net.TCPAddr).Port
		if cmd == "EPSV" {
			ss.reply("229 Entering Extended Passive Mode (|||%d|)", p)
		} else {
			ss.reply("227 Entering Passive Mode (10,9,8,7,%d,%d)", p/256, p%256)
		}
	case "REST":
		n, err := strconv.ParseInt(arg, 10, 64)
		if err != nil || n < 0 {
			ss.reply("501 Bad offset")
			return false
		}
		ss.rest = n
		ss.reply("350 Restarting at %d", n)
	case "STOR":
		p := ss.resolve(arg)
		parent, err := s.fs.Stat(ctx, vfs.Dir(p))
		if p == "" || err != nil || !parent.IsDir {
			ss.dropData()
			ss.reply("553 Could not create file")
			return false
		}
		if e, err := s.fs.Stat(ctx, p); err == nil && e.IsDir {
			ss.dropData()
			ss.reply("553 Is a directory")
			return false
		}
		s.stors.Add(1)
		ss.reply("150 Ok to send data")
		dc, err := ss.openData()
		if err != nil {
			ss.reply("425 Cannot open data connection")
			return false
		}
		data, cerr := io.ReadAll(dc)
		dc.Close()
		if cerr != nil {
			ss.reply("426 Connection closed; transfer aborted")
			return false
		}
		// 与真实服务器一样：连接正常关闭就把收到的数据（可能不完整）存下来
		_, _ = s.fs.Put(ctx, p, bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data)), Overwrite: true})
		ss.reply("226 Transfer complete")
	case "RETR":
		p := ss.resolve(arg)
		off := ss.rest
		ss.rest = 0
		e, err := s.fs.Stat(ctx, p)
		if p == "" || err != nil || e.IsDir {
			ss.dropData()
			ss.reply("550 Failed to open file")
			return false
		}
		rc, err := s.fs.Open(ctx, p, vfs.ReadOptions{Offset: off, Length: -1})
		if err != nil {
			ss.dropData()
			ss.reply("550 Failed to open file")
			return false
		}
		ss.reply("150 Opening BINARY mode data connection")
		dc, err := ss.openData()
		if err != nil {
			rc.Close()
			ss.reply("425 Cannot open data connection")
			return false
		}
		_, werr := io.Copy(dc, rc)
		rc.Close()
		dc.Close()
		if werr != nil {
			ss.reply("426 Connection closed; transfer aborted")
			return false
		}
		ss.reply("226 Transfer complete")
	case "LIST", "MLSD":
		if cmd == "MLSD" && !s.mlst {
			ss.dropData()
			ss.reply("500 Unknown command")
			return false
		}
		target := ss.cwd
		if arg != "" && !strings.HasPrefix(arg, "-") {
			target = ss.resolve(arg)
		}
		pg, err := s.fs.List(ctx, target, vfs.ListOptions{})
		if target == "" || err != nil {
			ss.dropData()
			ss.reply("550 Directory not found")
			return false
		}
		ss.reply("150 Here comes the directory listing")
		dc, err := ss.openData()
		if err != nil {
			ss.reply("425 Cannot open data connection")
			return false
		}
		w := bufio.NewWriter(dc)
		for _, e := range pg.Entries {
			if cmd == "MLSD" {
				fmt.Fprintf(w, "%s %s\r\n", facts(e), e.Name)
				continue
			}
			mode := "-rw-r--r--"
			if e.IsDir {
				mode = "drwxr-xr-x"
			}
			mt := e.ModTime.UTC()
			fmt.Fprintf(w, "%s    1 ftp      ftp      %12d %s %2d %5d %s\r\n", mode, e.Size, mt.Format("Jan"), mt.Day(), mt.Year(), e.Name)
		}
		w.Flush()
		dc.Close()
		ss.reply("226 Directory send OK")
	case "MLST":
		if !s.mlst {
			ss.reply("500 Unknown command")
			return false
		}
		p := ss.resolve(arg)
		e, err := s.fs.Stat(ctx, p)
		if p == "" || err != nil {
			ss.reply("550 No such file")
			return false
		}
		ss.reply("250-Listing %s\r\n %s %s\r\n250 End", arg, facts(e), arg)
	case "SIZE", "MDTM":
		p := ss.resolve(arg)
		e, err := s.fs.Stat(ctx, p)
		if p == "" || err != nil || e.IsDir {
			ss.reply("550 Could not get file size")
			return false
		}
		if cmd == "SIZE" {
			ss.reply("213 %d", e.Size)
		} else {
			ss.reply("213 %s", e.ModTime.UTC().Format("20060102150405"))
		}
	case "MFMT":
		ts, file, _ := strings.Cut(arg, " ")
		if _, err := time.Parse("20060102150405", ts); err != nil || ss.resolve(file) == "" {
			ss.reply("501 Bad arguments")
			return false
		}
		ss.reply("213 Modify=%s; %s", ts, file)
	case "DELE":
		p := ss.resolve(arg)
		e, err := s.fs.Stat(ctx, p)
		if p == "" || err != nil || e.IsDir {
			ss.reply("550 Delete operation failed")
			return false
		}
		_ = s.fs.Remove(ctx, p)
		ss.reply("250 Delete operation successful")
	case "RMD":
		p := ss.resolve(arg)
		e, err := s.fs.Stat(ctx, p)
		if p == "" || p == "/" || err != nil || !e.IsDir {
			ss.reply("550 Remove directory operation failed")
			return false
		}
		if pg, _ := s.fs.List(ctx, p, vfs.ListOptions{Limit: 1}); len(pg.Entries) > 0 {
			ss.reply("550 Directory not empty")
			return false
		}
		_ = s.fs.Remove(ctx, p)
		ss.reply("250 Remove directory operation successful")
	case "RNFR":
		p := ss.resolve(arg)
		if _, err := s.fs.Stat(ctx, p); p == "" || err != nil {
			ss.reply("550 RNFR command failed")
			return false
		}
		ss.rnfr = p
		ss.reply("350 Ready for RNTO")
	case "RNTO":
		to := ss.resolve(arg)
		if ss.rnfr == "" || to == "" {
			ss.reply("503 RNFR required first")
			return false
		}
		if parent, err := s.fs.Stat(ctx, vfs.Dir(to)); err != nil || !parent.IsDir {
			ss.reply("550 Rename failed")
			return false
		}
		if _, err := s.fs.Stat(ctx, to); err == nil && s.noOverwrite {
			ss.reply("553 Rename failed: file exists")
			return false
		}
		if _, err := s.fs.Move(ctx, ss.rnfr, to, true); err != nil {
			ss.reply("550 Rename failed")
			return false
		}
		ss.rnfr = ""
		ss.reply("250 Rename successful")
	case "MKD":
		p := ss.resolve(arg)
		parent, perr := s.fs.Stat(ctx, vfs.Dir(p))
		if _, err := s.fs.Stat(ctx, p); p == "" || err == nil || perr != nil || !parent.IsDir {
			ss.reply("550 Create directory operation failed")
			return false
		}
		_ = s.fs.Mkdir(ctx, p)
		ss.reply("257 \"%s\" created", arg)
	case "QUIT":
		ss.reply("221 Goodbye")
		return true
	default:
		ss.reply("502 Command not implemented")
	}
	return false
}

// testTLSConfig 生成一张自签名证书（127.0.0.1）。
func testTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "lemuni-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

type dialCounter struct{ n atomic.Int64 }

func (d *dialCounter) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.n.Add(1)
	var nd net.Dialer
	return nd.DialContext(ctx, network, addr)
}

func (s *testServer) config() vfs.Config {
	return vfs.Config{"host": "127.0.0.1", "port": float64(s.port()), "username": s.user, "password": s.pass,
		"tls": tlsNone, "root": "data 目录"}
}

func openT(t *testing.T, cfg vfs.Config, dial func(context.Context, string, string) (net.Conn, error)) *Storage {
	t.Helper()
	if dial == nil {
		var dc dialCounter
		dial = dc.dial
	}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st.(*Storage)
}

// noTemp 确认服务器上没有残留的临时文件。
func noTemp(t *testing.T, s *testServer) {
	t.Helper()
	var walk func(dir string)
	walk = func(dir string) {
		pg, err := s.fs.List(context.Background(), dir, vfs.ListOptions{})
		if err != nil {
			return
		}
		for _, e := range pg.Entries {
			if strings.HasPrefix(e.Name, tmpPrefix) {
				t.Errorf("残留临时文件 %s", e.Path)
			}
			if e.IsDir {
				walk(e.Path)
			}
		}
	}
	walk("/")
}

func TestConformanceMLSD(t *testing.T) {
	s := startServer(t, &testServer{mlst: true})
	_ = s.fs.Mkdir(context.Background(), "/data 目录")
	st := openT(t, s.config(), nil)
	vfstest.Run(t, st, vfstest.Options{BigSize: 6<<20 + 17, Features: driver{}.Features(nil)})
	noTemp(t, s)
}

func TestConformanceLIST(t *testing.T) {
	s := startServer(t, &testServer{noOverwrite: true})
	cfg := s.config()
	cfg["root"] = "/abs/根"
	_ = s.fs.Mkdir(context.Background(), "/abs/根")
	st := openT(t, cfg, nil)
	vfstest.Run(t, st, vfstest.Options{BigSize: 3 << 20, Features: driver{}.Features(nil)})
	noTemp(t, s)
}

func TestExplicitTLS(t *testing.T) {
	s := startServer(t, &testServer{mlst: true, tlsCfg: testTLSConfig(t)})
	cfg := s.config()
	cfg["tls"] = tlsExplicit
	// 默认校验证书：自签名证书应被拒绝
	st := openT(t, cfg, nil)
	if _, err := st.Stat(context.Background(), "/"); !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("自签名证书应被拒绝：%v", err)
	}
	cfg["insecure_skip_verify"] = true
	st = openT(t, cfg, nil)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/a/b.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	rc, err := st.Open(ctx, "/a/b.txt", vfs.ReadOptions{Offset: 1, Length: 3})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "ell" {
		t.Fatalf("区间读取 %q", b)
	}
	if s.dataTLS.Load() == 0 {
		t.Fatal("数据连接没有加密")
	}
}

func TestImplicitTLS(t *testing.T) {
	s := startServer(t, &testServer{mlst: true, tlsCfg: testTLSConfig(t), implicit: true})
	cfg := s.config()
	cfg["tls"] = tlsImplicit
	cfg["insecure_skip_verify"] = true
	st := openT(t, cfg, nil)
	ctx := context.Background()
	if err := st.Mkdir(ctx, "/x"); err != nil {
		t.Fatal(err)
	}
	pg, err := st.List(ctx, "/", vfs.ListOptions{})
	if err != nil || len(pg.Entries) != 1 || pg.Entries[0].Name != "x" {
		t.Fatalf("%+v %v", pg, err)
	}
}

func TestWrongPassword(t *testing.T) {
	s := startServer(t, &testServer{mlst: true})
	cfg := s.config()
	cfg["password"] = "wrong"
	st := openT(t, cfg, nil)
	_, err := st.Stat(context.Background(), "/")
	if !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("want ErrAuthExpired, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Fatal("错误里出现了密码")
	}
}

func TestRootMissing(t *testing.T) {
	s := startServer(t, &testServer{mlst: true})
	st := openT(t, s.config(), nil)
	if err := st.Test(context.Background()); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("根目录不存在时 Test 应报 ErrNotExist：%v", err)
	}
}

func TestConnectionLimitAndReuse(t *testing.T) {
	s := startServer(t, &testServer{mlst: true})
	_ = s.fs.Mkdir(context.Background(), "/data 目录")
	cfg := s.config()
	cfg["connections"] = float64(2)
	var dc dialCounter
	st := openT(t, cfg, dc.dial)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := fmt.Sprintf("/f%d", i)
			if _, err := st.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if n := s.logins.Load(); n > 2 {
		t.Fatalf("并发连接数上限 2，实际登录 %d 次", n)
	}
	// 读取时独占连接：两个读者都没关闭时第三个操作要等待，ctx 超时应返回
	r1, err := st.Open(ctx, "/f1", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.Open(ctx, "/f2", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	tctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	_, err = st.Stat(tctx, "/f3")
	cancel()
	if !errors.Is(err, vfs.ErrUnavailable) {
		t.Fatalf("连接用满时应等待并超时：%v", err)
	}
	r1.Close()
	r2.Close()
	if _, err := st.Stat(ctx, "/f3"); err != nil {
		t.Fatal(err)
	}
}

type slowReader struct {
	n      int
	cancel func()
}

func (r *slowReader) Read(b []byte) (int, error) {
	r.n += len(b)
	if r.n > 1<<20 {
		r.cancel()
		time.Sleep(50 * time.Millisecond)
	}
	for i := range b {
		b[i] = 'x'
	}
	return len(b), nil
}

func TestCanceledMidStream(t *testing.T) {
	s := startServer(t, &testServer{mlst: true})
	_ = s.fs.Mkdir(context.Background(), "/data 目录")
	st := openT(t, s.config(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := st.Put(ctx, "/big.bin", &slowReader{cancel: cancel}, vfs.PutOptions{Size: 8 << 20})
	if err == nil {
		t.Fatal("取消后应失败")
	}
	if _, err := st.Stat(context.Background(), "/big.bin"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("取消后留下了文件：%v", err)
	}
	// 临时文件由后台换连接删除
	deadline := time.Now().Add(5 * time.Second)
	for {
		found := false
		pg, _ := s.fs.List(context.Background(), "/data 目录", vfs.ListOptions{})
		for _, e := range pg.Entries {
			if strings.HasPrefix(e.Name, tmpPrefix) {
				found = true
			}
		}
		if !found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("临时文件没有被清理")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestConfigErrors(t *testing.T) {
	dial := (&dialCounter{}).dial
	bad := []vfs.Config{
		{},
		{"host": "ftp://x"},
		{"host": "a b"},
		{"host": "h", "tls": "ssl"},
		{"host": "h", "port": float64(70000)},
		{"host": "h", "username": "a\r\nb"},
	}
	for _, c := range bad {
		if _, err := (driver{}).Open(context.Background(), c, vfs.Deps{Dial: dial}); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("配置 %v 应报 ErrInvalidConfig：%v", c, err)
		}
	}
	st, err := (driver{}).Open(context.Background(), vfs.Config{"host": "h", "tls": tlsImplicit}, vfs.Deps{Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	if s := st.(*Storage); s.addr != "h:990" || s.user != "anonymous" {
		t.Fatalf("默认值不对：%s %s", s.addr, s.user)
	}
}
