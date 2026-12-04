package sftp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

const (
	testUser = "bob"
	testPass = "pa55-word"
)

type testServer struct {
	addr     string
	dir      string
	hostKey  ssh.Signer
	userKey  ssh.PublicKey
	allowExe bool
	ln       net.Listener
	mu       sync.Mutex
	conns    []net.Conn
}

// newTestServer 起一个进程内 SSH 服务：sftp 子系统服务一个临时目录；exec 只认 sha256sum，用 Go 计算。
func newTestServer(t *testing.T, allowExec bool) *testServer {
	t.Helper()
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(hk)
	if err != nil {
		t.Fatal(err)
	}
	ts := &testServer{dir: t.TempDir(), hostKey: signer, allowExe: allowExec}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ts.ln = ln
	ts.addr = ln.Addr().String()
	t.Cleanup(func() { ln.Close(); ts.dropAll() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			ts.mu.Lock()
			ts.conns = append(ts.conns, nc)
			ts.mu.Unlock()
			go ts.serve(nc)
		}
	}()
	return ts
}

func (ts *testServer) dropAll() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, c := range ts.conns {
		c.Close()
	}
	ts.conns = nil
}

func (ts *testServer) serve(nc net.Conn) {
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == testUser && string(pass) == testPass {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if ts.userKey != nil && c.User() == testUser && bytes.Equal(key.Marshal(), ts.userKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(ts.hostKey)
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, in, err := nch.Accept()
		if err != nil {
			continue
		}
		go ts.session(ch, in)
	}
}

func (ts *testServer) session(ch ssh.Channel, in <-chan *ssh.Request) {
	defer ch.Close()
	for req := range in {
		switch req.Type {
		case "subsystem":
			if string(req.Payload[4:]) != "sftp" {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(ts.dir))
			if err != nil {
				return
			}
			_ = srv.Serve()
			return
		case "exec":
			if !ts.allowExe {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			cmd := string(req.Payload[4:])
			status := uint32(1)
			if strings.HasPrefix(cmd, "sha256sum -- '") && strings.HasSuffix(cmd, "'") {
				p := strings.ReplaceAll(cmd[len("sha256sum -- '"):len(cmd)-1], `'\''`, "'")
				if b, err := os.ReadFile(localPath(p)); err == nil {
					sum := sha256.Sum256(b)
					fmt.Fprintf(ch, "%s  %s\n", hex.EncodeToString(sum[:]), p)
					status = 0
				}
			}
			var st [4]byte
			binary.BigEndian.PutUint32(st[:], status)
			ch.SendRequest("exit-status", false, st[:])
			return
		default:
			req.Reply(false, nil)
		}
	}
}

func dial(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func (ts *testServer) cfg(extra vfs.Config) vfs.Config {
	host, port, _ := net.SplitHostPort(ts.addr)
	c := vfs.Config{"host": host, "port": port, "username": testUser, "password": testPass, "root": remotePath(ts.dir)}
	for k, v := range extra {
		c[k] = v
	}
	return c
}

func open(t *testing.T, cfg vfs.Config, saved *map[string]any) *Storage {
	t.Helper()
	deps := vfs.Deps{Dial: dial, SaveConfig: func(ctx context.Context, m map[string]any) error {
		if saved != nil {
			if *saved == nil {
				*saved = map[string]any{}
			}
			for k, v := range m {
				(*saved)[k] = v
			}
		}
		return nil
	}}
	s, err := driver{}.Open(context.Background(), cfg, deps)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s.(*Storage)
}

func TestConformance(t *testing.T) {
	ts := newTestServer(t, true)
	s := open(t, ts.cfg(nil), nil)
	vfstest.Run(t, s, vfstest.Options{Features: hostFSFeatures()})
}

// 测试服务端是 pkg/sftp 的真实磁盘服务：服务器看到的是 POSIX 路径，Windows 上本机目录 C:\x 呈现为 /C:/x
// （与 Windows 上的 OpenSSH 一致）。驱动只认服务器给的 POSIX 路径，下面两个函数只在测试服务端一侧做换算。

// remotePath 把本机目录写成服务器上的路径。
func remotePath(local string) string {
	p := filepath.ToSlash(local)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// localPath 把服务器上的路径换回本机路径（exec 模拟 sha256sum 时用）。
func localPath(remote string) string {
	if runtime.GOOS == "windows" && len(remote) > 2 && remote[0] == '/' && remote[2] == ':' {
		remote = remote[1:]
	}
	return filepath.FromSlash(remote)
}

// hostFSFeatures 是测试服务端底下那块磁盘的文件名限制：服务端在 Windows 上时，
// 和真实的 Windows SFTP 服务器一样存不了 \ : * ? " < > | 与结尾的点和空格。其他平台不加限制。
func hostFSFeatures() vfs.Features {
	if runtime.GOOS == "windows" {
		return vfs.Features{ForbiddenChars: `\:*?"<>|`, NoTrailingDotSpace: true}
	}
	return vfs.Features{}
}

func TestHostKeyPinning(t *testing.T) {
	ts := newTestServer(t, false)
	var saved map[string]any
	s := open(t, ts.cfg(nil), &saved)
	if err := s.Test(context.Background()); err != nil {
		t.Fatalf("Test: %v", err)
	}
	want := ssh.FingerprintSHA256(ts.hostKey.PublicKey())
	if saved[keyFingerprint] != want {
		t.Fatalf("saved fingerprint %v, want %s", saved[keyFingerprint], want)
	}
	// 用固定的指纹再连：通过
	s2 := open(t, ts.cfg(vfs.Config{keyFingerprint: want}), nil)
	if err := s2.Test(context.Background()); err != nil {
		t.Fatalf("pinned Test: %v", err)
	}
	// 不带前缀、带填充的写法也接受
	s3 := open(t, ts.cfg(vfs.Config{keyFingerprint: strings.TrimPrefix(want, "SHA256:") + "="}), nil)
	if err := s3.Test(context.Background()); err != nil {
		t.Fatalf("pinned (bare) Test: %v", err)
	}
	// 服务器换了密钥：拒绝
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	os2, _ := ssh.NewSignerFromKey(other)
	bad := ssh.FingerprintSHA256(os2.PublicKey())
	var saved4 map[string]any
	s4 := open(t, ts.cfg(vfs.Config{keyFingerprint: bad}), &saved4)
	err := s4.Test(context.Background())
	if !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("mismatch: want ErrPermission, got %v", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("mismatch error should show actual fingerprint: %v", err)
	}
	if saved4 != nil {
		t.Errorf("mismatch must not overwrite saved fingerprint: %v", saved4)
	}
	if _, err := (driver{}).Open(context.Background(), ts.cfg(vfs.Config{keyFingerprint: "MD5:aa:bb"}), vfs.Deps{Dial: dial}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("bad fingerprint format: %v", err)
	}
}

func TestSaveConfigFailureBlocksUse(t *testing.T) {
	ts := newTestServer(t, false)
	s, err := driver{}.Open(context.Background(), ts.cfg(nil), vfs.Deps{Dial: dial, SaveConfig: func(context.Context, map[string]any) error {
		return errors.New("db down")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Stat(context.Background(), "/"); err == nil {
		t.Fatal("connection used although fingerprint could not be saved")
	}
}

func TestAuthFailure(t *testing.T) {
	ts := newTestServer(t, false)
	s := open(t, ts.cfg(vfs.Config{"password": "wrong"}), nil)
	err := s.Test(context.Background())
	if !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("want ErrAuthExpired, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Fatalf("error leaks password: %v", err)
	}
}

func TestPrivateKey(t *testing.T) {
	ts := newTestServer(t, false)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sp, _ := ssh.NewPublicKey(pub)
	ts.userKey = sp
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("kpass"))
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(blk))
	if _, err := (driver{}).Open(context.Background(), ts.cfg(vfs.Config{"password": "", "private_key": keyPEM}), vfs.Deps{Dial: dial}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("missing passphrase: want ErrInvalidConfig, got %v", err)
	}
	s := open(t, ts.cfg(vfs.Config{"password": "", "private_key": keyPEM, "passphrase": "kpass"}), nil)
	if err := s.Test(context.Background()); err != nil {
		t.Fatalf("key auth: %v", err)
	}
}

func TestReconnect(t *testing.T) {
	ts := newTestServer(t, false)
	s := open(t, ts.cfg(vfs.Config{"connections": 1}), nil)
	ctx := context.Background()
	if _, err := s.Put(ctx, "/a.txt", strings.NewReader("hi"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	ts.dropAll() // 服务器掐断全部连接
	if _, err := s.Stat(ctx, "/a.txt"); err != nil {
		t.Fatalf("Stat after disconnect should reconnect: %v", err)
	}
}

func TestHashAndRelativeRoot(t *testing.T) {
	ts := newTestServer(t, true)
	os.MkdirAll(filepath.Join(ts.dir, "sub dir"), 0o755)
	s := open(t, ts.cfg(vfs.Config{"root": "sub dir"}), nil)
	ctx := context.Background()
	if _, err := s.Put(ctx, "/it's.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ts.dir, "sub dir", "it's.txt")); err != nil {
		t.Fatalf("relative root not resolved against login dir: %v", err)
	}
	h, err := s.Hash(ctx, "/it's.txt", vfs.HashSHA256)
	if err != nil || h != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("Hash = %s %v", h, err)
	}
	if _, err := s.Hash(ctx, "/it's.txt", vfs.HashMD5); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("md5 on server without md5sum: want ErrNotSupported, got %v", err)
	}
	// 不允许 exec 的服务器
	ts2 := newTestServer(t, false)
	s2 := open(t, ts2.cfg(nil), nil)
	s2.Put(ctx, "/x", strings.NewReader("x"), vfs.PutOptions{Size: 1})
	if _, err := s2.Hash(ctx, "/x", vfs.HashSHA256); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("no exec: want ErrNotSupported, got %v", err)
	}
	if !s2.execBroken.Load() {
		t.Errorf("execBroken should be set")
	}
}

func TestNoHalfFile(t *testing.T) {
	ts := newTestServer(t, false)
	s := open(t, ts.cfg(nil), nil)
	ctx := context.Background()
	_, err := s.Put(ctx, "/d/half.bin", io.MultiReader(bytes.NewReader(make([]byte, 3<<20)), errSrc{}), vfs.PutOptions{Size: 8 << 20})
	if err == nil {
		t.Fatal("put should fail")
	}
	var left []string
	filepath.Walk(ts.dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			left = append(left, p)
		}
		return nil
	})
	if len(left) > 0 {
		t.Fatalf("files left: %v", left)
	}
}

type errSrc struct{}

func (errSrc) Read([]byte) (int, error) { return 0, errors.New("broken") }
