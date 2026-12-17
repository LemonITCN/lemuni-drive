package cos

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/minio/minio-go/v7/pkg/signer"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const oldHost = tBucket + ".cos.ap-guangzhou.myqcloud.com"

// autoServer 按 SNI 给证书，记录各域名收到的带签名请求，并按收到的主机名重算 SigV4 校验。
type autoServer struct {
	mu      sync.Mutex
	hits    map[string]int
	badSig  []string
	expired bool // myqcloud.com 给过期证书
	refuse  bool // myqcloud.com 连不上
	dead    bool // 全都连不上
}

func (s *autoServer) count(h string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[h]
}

func (s *autoServer) set(f func()) { s.mu.Lock(); f(); s.mu.Unlock() }

func newAutoServer(t *testing.T) (*autoServer, *http.Transport) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	issue := func(expired bool) *tls.Certificate {
		c := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{oldHost, tHost},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
		if expired {
			c.NotAfter = time.Now().Add(-time.Minute)
		}
		der, err := x509.CreateCertificate(rand.Reader, c, caCert, &caKey.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: caKey}
	}
	good, old := issue(false), issue(true)

	be := s3mem.New()
	if err := be.CreateBucket(tBucket); err != nil {
		t.Fatal(err)
	}
	h := gofakes3.New(be, gofakes3.WithoutVersioning(),
		gofakes3.WithHostBucketBase("cos.ap-guangzhou.tencentcos.cn", "cos.ap-guangzhou.myqcloud.com")).Server()
	s := &autoServer{hits: map[string]int{}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" { // 探测
			w.WriteHeader(http.StatusForbidden)
			return
		}
		date, _ := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
		chk, _ := http.NewRequest(r.Method, "https://"+r.Host+r.URL.RequestURI(), nil)
		_, signed, _ := strings.Cut(auth, "SignedHeaders=")
		signed, _, _ = strings.Cut(signed, ",")
		for _, k := range strings.Split(signed, ";") {
			if k != "host" {
				chk.Header.Set(k, r.Header.Get(k))
			}
		}
		// signer 用当前时间签名，跨秒时结果不同，只在同一秒内比较
		got := signer.SignV4(*chk, tID, tKey, "", "ap-guangzhou")
		s.mu.Lock()
		s.hits[r.Host]++
		if got.Header.Get("X-Amz-Date") == date.Format("20060102T150405Z") && got.Header.Get("Authorization") != auth {
			s.badSig = append(s.badSig, r.Method+" "+r.Host+r.URL.RequestURI())
		}
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	srv.TLS = &tls.Config{GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.expired && strings.HasSuffix(hi.ServerName, domainOld) {
			return old, nil
		}
		return good, nil
	}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	addr := srv.Listener.Addr().String()
	return s, &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool},
		DialContext: func(ctx context.Context, network, a string) (net.Conn, error) {
			s.mu.Lock()
			bad := s.dead || (s.refuse && strings.Contains(a, domainOld))
			s.mu.Unlock()
			if bad {
				return nil, &net.OpError{Op: "dial", Err: errors.New("refused")}
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
}

func autoRoundTrip(t *testing.T, st *storage, name, body string) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.Put(ctx, "/"+name, strings.NewReader(body), vfs.PutOptions{Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	rc, err := st.Open(ctx, "/"+name, vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if b, err := io.ReadAll(rc); err != nil || !bytes.Equal(b, []byte(body)) {
		t.Fatalf("%q %v", b, err)
	}
}

func TestAutoDomain(t *testing.T) {
	for _, tc := range []struct {
		name, domain, want string
		set                func(s *autoServer)
	}{
		{"正常用旧域名", "", oldHost, func(*autoServer) {}},
		{"证书过期换新域名", "", tHost, func(s *autoServer) { s.expired = true }},
		{"连不上换新域名", "auto", tHost, func(s *autoServer) { s.refuse = true }},
		{"指定了就不换", "tencentcos.cn", tHost, func(*autoServer) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, tr := newAutoServer(t)
			tc.set(s)
			st := openFake(t, vfs.Deps{HTTPClient: &http.Client{Transport: tr}}, vfs.Config{"domain": tc.domain})
			autoRoundTrip(t, st, "中文 a+b.txt", "hello")
			if len(s.hits) != 1 || s.hits[tc.want] == 0 || len(s.badSig) != 0 {
				t.Fatalf("应只访问 %s：%v，签名不对的 %v", tc.want, s.hits, s.badSig)
			}
			l, err := st.Link(context.Background(), "/中文 a+b.txt", vfs.LinkOptions{Expires: time.Minute})
			if err != nil || !strings.HasPrefix(l.URL, "https://"+tHost+"/") {
				t.Fatalf("预签名地址应固定用 tencentcos.cn：%v %v", l.URL, err)
			}
		})
	}
	t.Run("指定旧域名证书过期时报错不换", func(t *testing.T) {
		s, tr := newAutoServer(t)
		s.expired = true
		st := openFake(t, vfs.Deps{HTTPClient: &http.Client{Transport: tr}}, vfs.Config{"domain": "myqcloud.com"})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := st.List(ctx, "/", vfs.ListOptions{}); err == nil || s.count(tHost) != 0 {
			t.Fatalf("%v %v", err, s.hits)
		}
	})
}

// 用到一半换了网络：证书变坏要换域名，过了复查时间证书好了要换回来；网络全断时不下结论。
func TestAutoDomainSwitchesMidway(t *testing.T) {
	s, tr := newAutoServer(t)
	now := time.Now()
	at := &autoTransport{base: tr, accessKey: tID, secretKey: tKey, now: func() time.Time { return now }}
	get := func() error {
		req, _ := http.NewRequest(http.MethodGet, "https://"+oldHost+"/", nil)
		req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
		resp, err := at.RoundTrip(signer.SignV4(*req, tID, tKey, "", "ap-guangzhou"))
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		tr.CloseIdleConnections()
		return err
	}
	s.set(func() { s.dead = true })
	if get() == nil {
		t.Fatal("断网应报错")
	}
	s.set(func() { s.dead = false })
	step := func(what, host string) {
		t.Helper()
		before := s.count(host)
		if err := get(); err != nil || s.count(host) != before+1 {
			t.Fatalf("%s：%v %v", what, err, s.hits)
		}
	}
	step("网络恢复后用旧域名", oldHost)
	s.set(func() { s.expired = true })
	step("证书变坏后换新域名", tHost)
	s.set(func() { s.expired = false })
	step("复查时间没到仍用新域名", tHost)
	now = now.Add(recheckAfter + time.Second)
	step("复查后换回旧域名", oldHost)
	if len(s.badSig) != 0 {
		t.Fatalf("签名不对：%v", s.badSig)
	}
}
