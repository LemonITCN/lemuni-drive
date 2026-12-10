package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/config"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// Web 端（spec §10）的设置键。界面 / 菜单里的修改存进数据库，优先于配置文件，
// 但命令行参数与环境变量设置过的项固定不能改（Pinned）。
const (
	keyEnabled     = "server.enabled"
	keyListen      = "server.listen"
	keyPublicURL   = "server.public_url"
	keyTrusted     = "server.trusted_proxies"
	keyPlainHTTP   = "server.allow_plain_http"
	keyPrivateOnly = "server.private_only"
)

// pinEnv 是各设置项对应的环境变量（设置了就固定）。
var pinEnv = map[string]string{
	keyEnabled:     "LEMUNI_SERVER_ENABLED",
	keyListen:      "LEMUNI_LISTEN",
	keyPublicURL:   "LEMUNI_PUBLIC_URL",
	keyTrusted:     "LEMUNI_TRUSTED_PROXIES",
	keyPlainHTTP:   "LEMUNI_ALLOW_PLAIN_HTTP",
	keyPrivateOnly: "LEMUNI_PLAIN_HTTP_PRIVATE_ONLY",
}

// serverSettings 是 Web 端的生效设置。
type serverSettings struct {
	Enabled        bool
	Listen         string
	PublicURL      string
	TrustedProxies []string
	AllowPlainHTTP bool
	PrivateOnly    bool
}

// serverCtl 管理 Web 端的监听（实现 api.ServerControl）。
type serverCtl struct {
	cfg    *config.Config
	flags  config.Flags
	st     *store.Store
	api    *api.Server
	dir    datadir.Dir
	log    *slog.Logger
	events engine.Events
	// announce 打开 Web 端且尚未初始化时，把初始化令牌告诉本机用户（终端 / 日志）。
	announce func(token string)

	mu      sync.Mutex
	srv     *http.Server
	want    string // 请求的监听地址
	addr    string // 实际监听地址
	lastErr string
}

func (c *serverCtl) pinned(key string) bool {
	switch key {
	case keyEnabled:
		if c.flags.ServerEnabled != nil {
			return true
		}
	case keyListen:
		if c.flags.Listen != nil {
			return true
		}
	case keyPublicURL:
		if c.flags.PublicURL != nil {
			return true
		}
	case keyTrusted:
		if c.flags.TrustedProxies != nil {
			return true
		}
	case keyPlainHTTP:
		if c.flags.AllowPlainHTTP != nil {
			return true
		}
	case keyPrivateOnly:
		if c.flags.PlainHTTPPrivateOnly != nil {
			return true
		}
	}
	if env := pinEnv[key]; env != "" {
		if v, ok := os.LookupEnv(env); ok && v != "" {
			return true
		}
	}
	return false
}

func (c *serverCtl) pinnedKeys() []string {
	var out []string
	for _, k := range []string{keyEnabled, keyListen, keyPublicURL, keyTrusted, keyPlainHTTP, keyPrivateOnly} {
		if c.pinned(k) {
			out = append(out, strings.TrimPrefix(k, "server."))
		}
	}
	return out
}

// effective 计算生效设置：固定项取配置；其余项数据库里有值时取数据库。
func (c *serverCtl) effective(ctx context.Context) serverSettings {
	s := serverSettings{Listen: c.cfg.Server.Listen, PublicURL: c.cfg.Server.PublicURL, TrustedProxies: append([]string(nil), c.cfg.Server.TrustedProxies...),
		AllowPlainHTTP: c.cfg.Server.AllowPlainHTTP, PrivateOnly: c.cfg.PlainHTTPPrivateOnly()}
	get := func(key string, dst any) {
		if c.pinned(key) {
			return
		}
		_ = c.st.GetSetting(ctx, key, dst)
	}
	if c.cfg.Server.Enabled != nil {
		s.Enabled = *c.cfg.Server.Enabled
	}
	get(keyEnabled, &s.Enabled)
	get(keyListen, &s.Listen)
	get(keyPublicURL, &s.PublicURL)
	get(keyTrusted, &s.TrustedProxies)
	get(keyPlainHTTP, &s.AllowPlainHTTP)
	get(keyPrivateOnly, &s.PrivateOnly)
	return s
}

// validate 校验设置并生成接口层的暴露参数（spec §10.2）。
func validateServer(s serverSettings) (api.Exposure, error) {
	exp := api.Exposure{AllowPlainHTTP: s.AllowPlainHTTP, PrivateOnly: s.PrivateOnly}
	host, port, err := net.SplitHostPort(s.Listen)
	if err != nil {
		return exp, apierr.Newf(apierr.CodeBadRequest, "监听地址 %q 不正确（例如 127.0.0.1:7800）", s.Listen)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return exp, apierr.Newf(apierr.CodeBadRequest, "监听端口 %q 不正确", port)
	}
	loopback := strings.EqualFold(host, "localhost")
	if a, err := netip.ParseAddr(host); err == nil {
		loopback = a.Unmap().IsLoopback()
	} else if host != "" && !loopback {
		return exp, apierr.Newf(apierr.CodeBadRequest, "监听地址只能写 IP（%q 不是 IP）", host)
	}
	if s.PublicURL != "" {
		u, err := url.Parse(s.PublicURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
			return exp, apierr.New(apierr.CodeBadRequest, "对外地址必须是 https://域名[:端口]，不带路径")
		}
		exp.PublicURL = u
	}
	for _, t := range s.TrustedProxies {
		p, err := config.ParsePrefix(t)
		if err != nil {
			return exp, apierr.Newf(apierr.CodeBadRequest, "反向代理地址 %q 不正确（写 IP 或网段）", t)
		}
		exp.TrustedProxies = append(exp.TrustedProxies, p)
	}
	if !loopback && len(exp.TrustedProxies) == 0 && !s.AllowPlainHTTP {
		return exp, apierr.Newf(apierr.CodeBadRequest, "监听地址 %s 不是回环地址：请在前面放 HTTPS 反向代理并配置受信任的反向代理地址，"+
			"或显式打开「允许明文 HTTP」（强烈不建议，口令与文件会明文传输）", s.Listen)
	}
	return exp, nil
}

// Status 实现 api.ServerControl。
func (c *serverCtl) Status(ctx context.Context) api.ServerStatus {
	s := c.effective(ctx)
	c.mu.Lock()
	running, lastErr, addr := c.srv != nil, c.lastErr, c.addr
	c.mu.Unlock()
	st := api.ServerStatus{Enabled: s.Enabled, Running: running, Listen: s.Listen, PublicURL: s.PublicURL, TrustedProxies: s.TrustedProxies,
		AllowPlainHTTP: s.AllowPlainHTTP, PrivateOnly: s.PrivateOnly, Error: lastErr, Pinned: c.pinnedKeys()}
	if running && addr != "" {
		st.Listen = addr
	}
	st.NeedsSetup = c.api.NeedsSetup(ctx)
	if st.NeedsSetup && running {
		if b, err := os.ReadFile(c.dir.SetupTokenPath()); err == nil {
			st.SetupToken = strings.TrimSpace(string(b))
		}
	}
	return st
}

// Update 实现 api.ServerControl：校验后保存，并按需要启动、重启或关闭监听。
func (c *serverCtl) Update(ctx context.Context, p api.ServerPatch) (api.ServerStatus, error) {
	cur := c.effective(ctx)
	next := cur
	type change struct {
		key string
		val any
	}
	var changes []change
	set := func(key string, val any) error {
		if c.pinned(key) {
			return apierr.Newf(apierr.CodeBadRequest, "%s 已由命令行参数或环境变量（%s）固定，不能在这里修改", strings.TrimPrefix(key, "server."), pinEnv[key])
		}
		changes = append(changes, change{key, val})
		return nil
	}
	if p.Enabled != nil {
		if err := set(keyEnabled, *p.Enabled); err != nil {
			return api.ServerStatus{}, err
		}
		next.Enabled = *p.Enabled
	}
	if p.Listen != nil {
		if err := set(keyListen, strings.TrimSpace(*p.Listen)); err != nil {
			return api.ServerStatus{}, err
		}
		next.Listen = strings.TrimSpace(*p.Listen)
	}
	if p.PublicURL != nil {
		v := strings.TrimRight(strings.TrimSpace(*p.PublicURL), "/")
		if err := set(keyPublicURL, v); err != nil {
			return api.ServerStatus{}, err
		}
		next.PublicURL = v
	}
	if p.TrustedProxies != nil {
		var list []string
		for _, t := range *p.TrustedProxies {
			if t = strings.TrimSpace(t); t != "" {
				list = append(list, t)
			}
		}
		if len(list) > 64 {
			return api.ServerStatus{}, apierr.BadRequest("受信任的反向代理最多 64 条")
		}
		if err := set(keyTrusted, list); err != nil {
			return api.ServerStatus{}, err
		}
		next.TrustedProxies = list
	}
	if p.AllowPlainHTTP != nil {
		if err := set(keyPlainHTTP, *p.AllowPlainHTTP); err != nil {
			return api.ServerStatus{}, err
		}
		next.AllowPlainHTTP = *p.AllowPlainHTTP
	}
	if p.PrivateOnly != nil {
		if err := set(keyPrivateOnly, *p.PrivateOnly); err != nil {
			return api.ServerStatus{}, err
		}
		next.PrivateOnly = *p.PrivateOnly
	}
	exp, err := validateServer(next)
	if err != nil {
		return api.ServerStatus{}, err
	}
	for _, ch := range changes {
		if err := c.st.SetSetting(ctx, ch.key, ch.val); err != nil {
			return api.ServerStatus{}, err
		}
	}
	if err := c.apply(ctx, next, exp); err != nil {
		return c.Status(ctx), err
	}
	return c.Status(ctx), nil
}

// start 守护进程启动时按生效设置打开 Web 端（如果开着）。
func (c *serverCtl) start(ctx context.Context) {
	s := c.effective(ctx)
	if !s.Enabled {
		return
	}
	exp, err := validateServer(s)
	if err != nil {
		c.setErr(err.Error())
		c.log.Error("无法打开 Web 端", "err", err.Error())
		return
	}
	if err := c.apply(ctx, s, exp); err != nil {
		c.log.Error("无法打开 Web 端", "err", err.Error())
	}
}

func (c *serverCtl) setErr(msg string) {
	c.mu.Lock()
	c.lastErr = msg
	c.mu.Unlock()
}

// apply 让监听状态与设置一致。
func (c *serverCtl) apply(ctx context.Context, s serverSettings, exp api.Exposure) error {
	c.api.SetExposure(exp)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !s.Enabled {
		if c.srv != nil {
			// 立即停止监听并断开全部网络连接（spec §10.1）；会话记录保留
			_ = c.srv.Close()
			c.srv, c.addr = nil, ""
			c.log.Info("Web 端已关闭")
			c.publish(false)
		}
		c.lastErr = ""
		return nil
	}
	if c.srv != nil && c.want == s.Listen {
		c.lastErr = ""
		return nil
	}
	if c.srv != nil {
		_ = c.srv.Close()
		c.srv, c.addr = nil, ""
	}
	if c.api.NeedsSetup(ctx) {
		tok, err := auth.EnsureSetupToken(c.dir.SetupTokenPath())
		if err != nil {
			c.lastErr = "生成初始化令牌失败"
			return err
		}
		if c.announce != nil {
			c.announce(tok)
		}
	}
	ln, err := net.Listen("tcp", s.Listen)
	if err != nil {
		c.lastErr = fmt.Sprintf("监听 %s 失败：%v", s.Listen, err)
		return apierr.New(apierr.CodeUnavailable, c.lastErr)
	}
	srv := &http.Server{
		Handler:           c.api.PublicHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(c.log.Handler(), slog.LevelDebug),
	}
	c.srv, c.want, c.addr, c.lastErr = srv, s.Listen, ln.Addr().String(), ""
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			c.log.Error("Web 端异常退出", "err", err.Error())
			c.mu.Lock()
			if c.srv == srv {
				c.srv, c.addr, c.lastErr = nil, "", "Web 端异常退出："+err.Error()
			}
			c.mu.Unlock()
		}
	}()
	c.log.Info("Web 端已打开", "listen", c.addr, "public_url", s.PublicURL, "trusted_proxies", len(exp.TrustedProxies), "allow_plain_http", s.AllowPlainHTTP)
	if s.AllowPlainHTTP {
		c.log.Warn("Web 端允许明文 HTTP：口令与文件会明文传输，只建议在可信的局域网里使用")
	}
	c.publish(true)
	return nil
}

func (c *serverCtl) publish(on bool) {
	if c.events != nil {
		c.events.Publish(engine.Event{Type: "server.status", Data: map[string]any{"running": on, "listen": c.addr}})
	}
}

// stop 关闭 Web 端（守护进程退出时）：先优雅关闭，超时后强制断开。
func (c *serverCtl) stop(ctx context.Context) {
	c.mu.Lock()
	srv := c.srv
	c.srv, c.addr = nil, ""
	c.mu.Unlock()
	if srv == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
	}
}
