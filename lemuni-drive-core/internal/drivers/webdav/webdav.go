// Package webdav 是 WebDAV 驱动（RFC 4918）：坚果云、NextCloud / ownCloud、OpenList / Alist、群晖等。
//
// 没有用 gowebdav，而是自己发 PROPFIND / GET / PUT / MOVE / COPY / MKCOL / DELETE，以便：
// 流式上传、区间读取、按 RFC 处理 Overwrite 前置条件、精确地把状态码归类到 vfs.Err*。
//
// 写入流程：先 PUT 到同目录下的临时名（.lemuni-part-*），成功后再 MOVE 为正式名，
// 失败时删除临时文件——很多服务端（包括 golang.org/x/net/webdav）在上传中断时会留下半个文件，必须这样才满足契约。
package webdav

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// tmpPrefix 是上传过程中的临时文件前缀，List 时隐藏。
const tmpPrefix = ".lemuni-part-"

// 预设。
const (
	presetGeneric    = "generic"
	presetJianguoyun = "jianguoyun"
	presetNextcloud  = "nextcloud"
	presetOwncloud   = "owncloud"
	presetOpenList   = "openlist"
	presetSynology   = "synology"
)

// presetURL 是预设的默认地址（只有坚果云地址固定，其余需要用户填自己的主机）。
var presetURL = map[string]string{
	presetJianguoyun: "https://dav.jianguoyun.com/dav/",
}

func init() { vfs.Register(driver{}) }

type driver struct{}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID:      "webdav",
		Name:    "WebDAV",
		NameEN:  "WebDAV",
		Group:   "protocol",
		Network: true,
		Icon:    "webdav",
		Fields: []vfs.Field{
			{
				Key: "preset", Label: "服务类型", LabelEN: "Service", Type: "select", Default: presetGeneric,
				Options: []vfs.Option{
					{Value: presetGeneric, Label: "通用 WebDAV", LabelEN: "Generic WebDAV"},
					{Value: presetJianguoyun, Label: "坚果云", LabelEN: "Jianguoyun (Nutstore)"},
					{Value: presetNextcloud, Label: "Nextcloud", LabelEN: "Nextcloud"},
					{Value: presetOwncloud, Label: "ownCloud", LabelEN: "ownCloud"},
					{Value: presetOpenList, Label: "OpenList / Alist", LabelEN: "OpenList / Alist"},
					{Value: presetSynology, Label: "群晖 WebDAV Server", LabelEN: "Synology WebDAV Server"},
				},
				Help: "选择后会套用对应服务的默认地址与兼容处理。通用 WebDAV：其他任何标准 WebDAV 服务。坚果云：地址自动填 https://dav.jianguoyun.com/dav/，" +
					"密码要用坚果云「账户信息 → 安全选项 → 第三方应用管理」里生成的应用密码。" +
					"Nextcloud / ownCloud：上传时保留文件的修改时间。OpenList / Alist、群晖 WebDAV Server 与通用 WebDAV 处理方式相同，选它们只是方便对照地址格式。",
				HelpEN: "Applies the service's default URL and quirks. Generic covers any standard WebDAV server. Nutstore fills https://dav.jianguoyun.com/dav/ and needs an app password " +
					"from Account → Security → Third-party apps. Nextcloud / ownCloud keep file modification times on upload. OpenList / Alist and Synology behave like Generic.",
			},
			{
				Key: "url", Label: "地址", LabelEN: "URL", Type: "text", Endpoint: true,
				Placeholder: "https://example.com/remote.php/dav/files/用户名/",
				Help:        "WebDAV 根地址（含路径）。Nextcloud：https://主机/remote.php/dav/files/用户名/；OpenList / Alist：http://主机:5244/dav/；群晖：https://主机:5006/。选坚果云时可留空。",
				HelpEN:      "WebDAV root URL including the path. Nextcloud: https://host/remote.php/dav/files/USER/; OpenList: http://host:5244/dav/; Synology: https://host:5006/. May be empty for Nutstore.",
			},
			{Key: "username", Label: "用户名", LabelEN: "Username", Type: "text",
				Help:   "WebDAV 账号名：坚果云填注册邮箱；Nextcloud、群晖、OpenList 填登录用户名。服务允许匿名访问时留空。",
				HelpEN: "WebDAV account name: the sign-up email for Nutstore, the login name for Nextcloud, Synology and OpenList. Leave empty for anonymous access."},
			{
				Key: "password", Label: "密码", LabelEN: "Password", Type: "password", Secret: true,
				Help:   "账号的密码。坚果云必须用应用密码；开启了两步验证的 Nextcloud 也要在「安全」设置里生成应用密码。",
				HelpEN: "Password of the account. Nutstore requires an app password, as does Nextcloud with two-factor authentication.",
			},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{NameMaxLen: 255}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	preset := cfg.String("preset")
	if preset == "" {
		preset = presetGeneric
	}
	raw := cfg.String("url")
	if raw == "" {
		raw = presetURL[preset]
	}
	if raw == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少必填项：url")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "地址必须是 http:// 或 https:// 开头的完整 URL")
	}
	if u.User != nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "请不要把用户名密码写在地址里，分别填到用户名和密码中")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "地址里不能带查询参数或 #")
	}
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	s := &Storage{
		client:   deps.HTTPClient,
		scheme:   u.Scheme,
		host:     u.Host,
		basePath: strings.TrimRight(u.Path, "/"),
		baseEsc:  strings.TrimRight(u.EscapedPath(), "/"),
		user:     cfg.String("username"),
		pass:     cfg.Raw("password"),
		preset:   preset,
		spoolDir: deps.SpoolDir,
		log:      deps.Log,
		cache:    map[string]cached{},
	}
	if u.Scheme == "http" && s.user != "" && deps.Log != nil {
		deps.Log.Warn("WebDAV 使用明文 http 传输，用户名密码可能被窃听，建议改用 https", "host", u.Host)
	}
	return s, nil
}

// Storage 是一个 WebDAV 存储实例。
type Storage struct {
	client   *http.Client
	scheme   string
	host     string
	basePath string // 解码后的根路径，无结尾 /
	baseEsc  string // 编码后的根路径，无结尾 /
	user     string
	pass     string
	preset   string
	spoolDir string
	log      vfs.Logger

	mu    sync.Mutex
	cache map[string]cached // 路径 → 最近一次看到的条目（Open 判断目录、Mkdir 判断父目录用）
}

type cached struct {
	e   vfs.Entry
	exp time.Time
}

const cacheTTL = 30 * time.Second

var (
	_ vfs.Storage = (*Storage)(nil)
	_ vfs.Mover   = (*Storage)(nil)
	_ vfs.Copier  = (*Storage)(nil)
	_ vfs.Quotaer = (*Storage)(nil)
	_ vfs.Tester  = (*Storage)(nil)
)

// Close 实现 vfs.Storage。
func (s *Storage) Close() error { return nil }

// urlFor 返回规范路径对应的完整 URL；dir 为 true 时以 / 结尾（集合）。
func (s *Storage) urlFor(p string, dir bool) string {
	var b strings.Builder
	b.WriteString(s.scheme)
	b.WriteString("://")
	b.WriteString(s.host)
	b.WriteString(s.baseEsc)
	if p != "/" {
		for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
			b.WriteByte('/')
			b.WriteString(url.PathEscape(seg))
		}
	}
	if dir || p == "/" {
		b.WriteByte('/')
	}
	return b.String()
}

// hrefPath 把服务端返回的 href 转换为规范路径；转换不了返回 ""。
func (s *Storage) hrefPath(href string) string {
	hp := href
	if u, err := url.Parse(href); err == nil {
		hp = u.Path
	} else if d, err := url.PathUnescape(href); err == nil {
		hp = d
	}
	hp = strings.TrimRight(hp, "/")
	base := s.basePath
	var rest string
	switch {
	case strings.HasPrefix(hp, base):
		rest = hp[len(base):]
	case len(hp) >= len(base) && strings.EqualFold(hp[:len(base)], base):
		rest = hp[len(base):]
	default:
		return ""
	}
	if rest == "" {
		return "/"
	}
	if !strings.HasPrefix(rest, "/") {
		return ""
	}
	p, err := vfs.CleanPath(rest)
	if err != nil {
		return ""
	}
	return p
}

func randHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- 请求与重试 ----

// bodyFunc 每次调用返回一份新的请求体（用于重试）；返回 nil 表示无请求体。
type bodyFunc func() (io.ReadCloser, int64, error)

// do 发送请求。retry 为 true 时对网络错误与 408 / 423 / 429 / 5xx 指数退避重试（最多 5 次）；
// 只对幂等且请求体可以重放的请求打开。
func (s *Storage) do(ctx context.Context, method, u string, hdr http.Header, body bodyFunc, retry bool) (*http.Response, error) {
	attempts := 1
	if retry {
		attempts = 5
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			wait := time.Duration(500<<uint(i-1)) * time.Millisecond
			if re, ok := lastErr.(*retryAfter); ok && re.d > 0 {
				wait = re.d
			}
			if wait > 30*time.Second {
				wait = 30 * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		var rc io.ReadCloser = http.NoBody
		var n int64
		if body != nil {
			var err error
			rc, n, err = body()
			if err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rc)
		if err != nil {
			rc.Close()
			return nil, err
		}
		if body != nil {
			req.ContentLength = n
			if n == 0 {
				req.Body = http.NoBody
			}
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		if s.user != "" || s.pass != "" {
			req.SetBasicAuth(s.user, s.pass)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			continue
		}
		// 423 Locked 多数是同一资源上另一个请求持有的临时锁（服务端在 MKCOL / DELETE 等期间自动加锁），稍后重试即可
		if retry && (resp.StatusCode == 408 || resp.StatusCode == 423 || resp.StatusCode == 429 || (resp.StatusCode >= 500 && resp.StatusCode != 501 && resp.StatusCode != 507)) && i < attempts-1 {
			lastErr = &retryAfter{d: parseRetryAfter(resp.Header.Get("Retry-After"))}
			drain(resp)
			continue
		}
		return resp, nil
	}
	if ra, ok := lastErr.(*retryAfter); ok {
		return nil, vfs.Errorf("request", "", vfs.ErrUnavailable, "WebDAV 服务器多次返回繁忙（等待 %s 后重试）", ra.d)
	}
	return nil, lastErr
}

type retryAfter struct{ d time.Duration }

func (r *retryAfter) Error() string { return "retry" }

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

func drain(resp *http.Response) {
	_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
	resp.Body.Close()
}

// netErr 把请求失败归类。
func netErr(op, p string, err error) error {
	var ve *vfs.Error
	if errors.As(err, &ve) {
		if ve.Path == "" {
			ve.Op, ve.Path = op, p
		}
		return ve
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "连接 WebDAV 服务器失败", Err: err}
}

// statusErr 把非成功状态码归类，并关闭响应体。响应体内容不进错误（可能含服务端内部信息）。
func statusErr(op, p string, resp *http.Response) error {
	code := resp.StatusCode
	ra := parseRetryAfter(resp.Header.Get("Retry-After"))
	drain(resp)
	e := &vfs.Error{Op: op, Path: p}
	switch {
	case code == 401:
		e.Kind, e.Message = vfs.ErrAuthExpired, "用户名或密码错误，或应用密码已失效"
	case code == 403:
		e.Kind, e.Message = vfs.ErrPermission, "服务器拒绝了此操作（403）"
	case code == 404 || code == 410:
		e.Kind, e.Message = vfs.ErrNotExist, "文件或目录不存在"
	case code == 405:
		e.Kind, e.Message = vfs.ErrNotSupported, "服务器不允许此操作（405）"
	case code == 409:
		e.Kind, e.Message = vfs.ErrNotExist, "父目录不存在（409）"
	case code == 412:
		e.Kind, e.Message = vfs.ErrExist, "目标已存在"
	case code == 413:
		e.Kind, e.Message = vfs.ErrTooLarge, "文件超过服务器允许的大小"
	case code == 414:
		e.Kind, e.Message = vfs.ErrInvalidPath, "路径过长"
	case code == 423:
		e.Kind, e.Message = vfs.ErrConflict, "文件被锁定"
	case code == 429:
		e.Kind, e.Message, e.Retry = vfs.ErrRateLimited, "请求过于频繁，被服务器限流", ra
	case code == 507:
		e.Kind, e.Message = vfs.ErrQuotaExceeded, "存储空间不足"
	case code == 207:
		e.Kind, e.Message = vfs.ErrConflict, "部分条目操作失败"
	case code >= 500:
		e.Kind, e.Message, e.Retry = vfs.ErrUnavailable, "WebDAV 服务器错误（"+strconv.Itoa(code)+"）", ra
	default:
		e.Kind, e.Message = vfs.ErrUnavailable, "WebDAV 服务器返回意外状态 "+strconv.Itoa(code)
	}
	return e
}

// ---- 条目缓存 ----

func (s *Storage) cacheGet(p string) (vfs.Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cache[p]
	if !ok || time.Now().After(c.exp) {
		return vfs.Entry{}, false
	}
	return c.e, true
}

func (s *Storage) cachePut(es ...vfs.Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) > 20000 {
		s.cache = map[string]cached{}
	}
	exp := time.Now().Add(cacheTTL)
	for _, e := range es {
		s.cache[e.Path] = cached{e: e, exp: exp}
	}
}

// cacheDrop 删除 p 及其下全部缓存。
func (s *Storage) cacheDrop(ps ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range ps {
		for k := range s.cache {
			if vfs.IsUnder(k, p) {
				delete(s.cache, k)
			}
		}
	}
}
