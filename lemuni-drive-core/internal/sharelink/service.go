package sharelink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 默认值与上限（spec §8.4）。
const (
	DefaultSessionTTL       = 10 * time.Minute
	DefaultMaxSessions      = 32
	DefaultInspectPerMinute = 30
	DefaultSavePerMinute    = 10
	DefaultDepth            = 1
	MaxDepth                = 10
	DefaultMaxEntries       = 500
	MaxEntries              = 5000
	// MaxSavePaths 是一次转存最多给出的分享内路径数。
	MaxSavePaths = 1000
	// MaxExpand 是转存时递归展开（有 include / exclude 时）的条目上限。
	MaxExpand = 100000
	// maxPages 是单次列目录最多跟随的分页数（防驱动返回循环游标）。
	maxPages = 10000
	// maxShortHops 是短链接最多跟随的跳转次数。
	maxShortHops = 3

	// Anonymous 是匿名打开时 opened_via 的值。
	Anonymous = "anonymous"
	// StagingRoot 是跨网盘中转目录（中转存储里的 /.lemuni-staging/<任务 ID>/）。
	StagingRoot = "/.lemuni-staging"
)

// 审计动作。
const (
	actInspect = audit.ActShareInspect
	actSave    = audit.ActShareSave
)

// TaskCreator 由 internal/transfer 实现：创建 share_save 任务（提取码加密保存在任务断点里）。
type TaskCreator interface {
	CreateShareSave(ctx context.Context, p *engine.Principal, spec engine.TaskSpec, password string) (engine.Task, error)
}

// Options 是分享链接服务的依赖与参数。
type Options struct {
	Engine *engine.Engine
	Log    *slog.Logger
	// HTTPClient 用于短链接跟随与匿名打开；为 nil 时用 netsafe 公网客户端（拒绝内网、回环与云元数据地址）。
	// 匿名打开时还会限制只能访问该网盘声明的域名。
	HTTPClient       *http.Client
	SessionTTL       time.Duration
	MaxSessions      int // 每账号
	InspectPerMinute int // 每账号；负数表示不限
	SavePerMinute    int // 每账号；负数表示不限
	Now              func() time.Time
}

// Service 是分享链接服务。
type Service struct {
	opt     Options
	eng     *engine.Engine
	log     *slog.Logger
	cache   *sessionCache
	inspect *limiter
	save    *limiter
	tasks   TaskCreator
}

// New 创建服务。
func New(opt Options) *Service {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.SessionTTL <= 0 {
		opt.SessionTTL = DefaultSessionTTL
	}
	if opt.MaxSessions <= 0 {
		opt.MaxSessions = DefaultMaxSessions
	}
	if opt.InspectPerMinute == 0 {
		opt.InspectPerMinute = DefaultInspectPerMinute
	}
	if opt.SavePerMinute == 0 {
		opt.SavePerMinute = DefaultSavePerMinute
	}
	if opt.HTTPClient == nil {
		opt.HTTPClient = netsafe.PublicClient(60 * time.Second)
	}
	return &Service{opt: opt, eng: opt.Engine, log: opt.Log,
		cache:   newSessionCache(opt.SessionTTL, opt.MaxSessions, opt.Now),
		inspect: newLimiter(opt.InspectPerMinute, opt.Now), save: newLimiter(opt.SavePerMinute, opt.Now)}
}

// SetTasks 注入任务创建方（internal/transfer 在创建时调用）。
func (s *Service) SetTasks(t TaskCreator) { s.tasks = t }

// Parse 识别文本里的全部分享链接（不联网）。
func (s *Service) Parse(text string) []Link { return Parse(text) }

// ---------- 选链接 ----------

// pick 选出要处理的链接：index 指定的，或第一个可支持的。password 非空时覆盖识别出的提取码。
func pick(text, password string, index *int) (Link, error) {
	links := Parse(text)
	if len(links) == 0 {
		return Link{}, apierr.BadRequest("没有在文本里找到网盘分享链接")
	}
	var l Link
	if index != nil {
		if *index < 0 || *index >= len(links) {
			return Link{}, apierr.BadRequest("index 超出范围：文本里识别出 %d 个链接（从 0 开始编号）", len(links))
		}
		l = links[*index]
		if !l.Supported {
			return Link{}, apierr.Newf(apierr.CodeNotSupported, "暂不支持%s的分享链接", l.ProviderName)
		}
	} else {
		found := false
		var names []string
		for _, c := range links {
			if c.Supported {
				l, found = c, true
				break
			}
			names = append(names, c.ProviderName)
		}
		if !found {
			return Link{}, apierr.Newf(apierr.CodeNotSupported, "暂不支持%s的分享链接", strings.Join(uniq(names), "、"))
		}
	}
	return l.withPassword(strings.TrimSpace(password)), nil
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// resolveShort 跟随短链接的跳转（只跟随已知短链域名，最多 3 跳，每一跳都必须落在已知网盘或已知短链域名上）。
func (s *Service) resolveShort(ctx context.Context, l Link) (Link, error) {
	c := *s.opt.HTTPClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if c.Timeout == 0 {
		c.Timeout = 15 * time.Second
	}
	cur := l.raw
	for hop := 0; hop < maxShortHops; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur.String(), nil)
		if err != nil {
			return Link{}, apierr.BadRequest("短链接地址不正确")
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LemuniDrive)")
		resp, err := c.Do(req)
		if err != nil {
			if errors.Is(err, netsafe.ErrBlocked) {
				return Link{}, err
			}
			return Link{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "打开短链接失败，请稍后重试")
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode < 300 || resp.StatusCode > 399 || loc == "" {
			return Link{}, apierr.BadRequest("短链接没有跳转到网盘分享页（可能已失效）")
		}
		nu, err := cur.Parse(loc)
		if err != nil || (nu.Scheme != "http" && nu.Scheme != "https") || nu.Host == "" {
			return Link{}, apierr.BadRequest("短链接跳转到了不正确的地址")
		}
		next, ok := classify(nu.String(), l.ref.Password)
		if !ok {
			return Link{}, apierr.BadRequest("短链接指向的不是已知网盘的分享链接")
		}
		if !next.Supported {
			return Link{}, apierr.Newf(apierr.CodeNotSupported, "短链接指向%s的分享，暂不支持", next.ProviderName)
		}
		if !next.short {
			return next, nil
		}
		cur = next.raw
	}
	return Link{}, apierr.BadRequest("短链接跳转次数过多")
}

// prepare 选链接并解析短链接。
func (s *Service) prepare(ctx context.Context, text, password string, index *int) (Link, error) {
	l, err := pick(text, password, index)
	if err != nil {
		return Link{}, err
	}
	if l.short {
		return s.resolveShort(ctx, l)
	}
	return l, nil
}

// ---------- 打开身份 ----------

// storageList 返回身份可见的存储（「对 AI 隐藏」的对 AI 身份不出现）。
func (s *Service) storageList(ctx context.Context, p *engine.Principal) ([]engine.StorageInfo, error) {
	list, err := s.eng.Storages().List(ctx, p)
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, si := range list {
		if si.HiddenAI && (p.IsAI() || p.Token != nil) {
			continue
		}
		out = append(out, si)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func permOf(si engine.StorageInfo) engine.Perm {
	pm, _ := engine.ParsePerm(si.MyPerm)
	return pm
}

// candidates 是同网盘、状态正常、权限至少 need 的存储（按名字排序）。
func (s *Service) candidates(ctx context.Context, p *engine.Principal, provider string, need engine.Perm) ([]engine.StorageInfo, error) {
	list, err := s.storageList(ctx, p)
	if err != nil {
		return nil, err
	}
	var out []engine.StorageInfo
	for _, si := range list {
		if si.Driver != provider || si.Disabled || si.Remote != 0 || (si.Status != "" && si.Status != "ok") {
			continue
		}
		if permOf(si) < need || (need >= engine.PermWrite && si.ReadOnly) {
			continue
		}
		out = append(out, si)
	}
	return out, nil
}

// storageByName 找身份可见的存储（不区分大小写）。
func (s *Service) storageByName(ctx context.Context, p *engine.Principal, name string) (engine.StorageInfo, error) {
	name = strings.Trim(strings.TrimSpace(name), "/")
	list, err := s.storageList(ctx, p)
	if err != nil {
		return engine.StorageInfo{}, err
	}
	for _, si := range list {
		if strings.EqualFold(si.Name, name) {
			return si, nil
		}
	}
	return engine.StorageInfo{}, vfs.Errorf("share", "/"+name, vfs.ErrNotExist, "存储 %s 不存在", name)
}

// storageOf 取存储实例（要求至少 need 权限）。
func (s *Service) storageOf(ctx context.Context, p *engine.Principal, name string, need engine.Perm) (*engine.Target, vfs.Storage, error) {
	t, err := s.eng.Locate(ctx, p, "/"+name, need)
	if err != nil {
		return nil, nil, err
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return nil, nil, err
	}
	return t, st, nil
}

func (s *Service) baseKey(p *engine.Principal, l Link) sessKey {
	return sessKey{acct: acctKey(p), caller: callerKey(p), provider: l.Provider, id: l.ref.ID, subPath: l.ref.SubPath, password: l.ref.Password}
}

// openWith 以某个存储的身份打开（有缓存时直接用缓存）。
func (s *Service) openWith(ctx context.Context, p *engine.Principal, l Link, name string) (vfs.ShareSession, error) {
	k := s.baseKey(p, l)
	k.via = name
	t, st, err := s.storageOf(ctx, p, name, engine.PermRead)
	if err != nil {
		return nil, err
	}
	if sess := s.cache.get(k); sess != nil {
		return sess, nil
	}
	op, ok := st.(vfs.ShareOpener)
	if !ok {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "存储 %s 不支持打开分享链接", name)
	}
	sess, err := op.OpenShare(ctx, l.ref)
	if err != nil {
		if errors.Is(err, vfs.ErrAuthExpired) {
			t.Note(err)
		}
		return nil, err
	}
	t.Note(nil)
	s.cache.put(k, sess)
	return sess, nil
}

// openAnon 匿名打开（网盘允许时）。出站只允许该网盘的域名。
func (s *Service) openAnon(ctx context.Context, p *engine.Principal, l Link, prov vfs.ShareProvider) (vfs.ShareSession, error) {
	k := s.baseKey(p, l)
	k.via = Anonymous
	if sess := s.cache.get(k); sess != nil {
		return sess, nil
	}
	base := s.opt.HTTPClient
	c := *base
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	c.Transport = hostGuard{base: rt, p: prov}
	deps := vfs.Deps{HTTPClient: &c, Dial: netsafe.Public().Dialer(), Log: s.log.With("share_provider", prov.ID)}
	sess, err := prov.OpenAnonymous(ctx, l.ref, deps)
	if err != nil {
		return nil, err
	}
	s.cache.put(k, sess)
	return sess, nil
}

// hostGuard 让匿名打开只能访问该网盘的域名。
type hostGuard struct {
	base http.RoundTripper
	p    vfs.ShareProvider
}

func (g hostGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if !providerAllows(g.p, r.URL.Hostname()) {
		return nil, fmt.Errorf("%w：分享只能访问%s的域名", netsafe.ErrBlocked, g.p.Name)
	}
	return g.base.RoundTrip(r)
}

// open 按 spec §8.4 的顺序选打开身份：via_storage → 可读的同网盘存储（按名字）→ 匿名 → 报 not_supported。
// 返回会话与 opened_via（存储名或 anonymous）。
func (s *Service) open(ctx context.Context, p *engine.Principal, l Link, via string) (vfs.ShareSession, string, error) {
	prov, ok := vfs.LookupShareProvider(l.Provider)
	if !ok {
		return nil, "", apierr.Newf(apierr.CodeNotSupported, "暂不支持%s的分享链接", l.ProviderName)
	}
	via = strings.Trim(strings.TrimSpace(via), "/")
	if via != "" {
		if via == Anonymous {
			if prov.OpenAnonymous == nil {
				return nil, "", apierr.Newf(apierr.CodeNotSupported, "%s的分享不能匿名打开，请先添加一个已登录的%s存储", prov.Name, prov.Name)
			}
			sess, err := s.openAnon(ctx, p, l, prov)
			return sess, Anonymous, err
		}
		si, err := s.storageByName(ctx, p, via)
		if err != nil {
			return nil, "", err
		}
		if si.Driver != l.Provider {
			return nil, "", apierr.Newf(apierr.CodeInvalidConfig, "via_storage 必须是%s存储（%s 是 %s）", prov.Name, si.Name, si.Driver)
		}
		sess, err := s.openWith(ctx, p, l, si.Name)
		return sess, si.Name, err
	}
	cands, err := s.candidates(ctx, p, l.Provider, engine.PermRead)
	if err != nil {
		return nil, "", err
	}
	var soft error
	for _, si := range cands {
		sess, err := s.openWith(ctx, p, l, si.Name)
		if err == nil {
			return sess, si.Name, nil
		}
		// 这个存储做不到（开放平台模式、登录失效、暂时不可用）：换下一个；分享本身的问题直接返回
		if errors.Is(err, vfs.ErrNotSupported) || errors.Is(err, vfs.ErrAuthExpired) || errors.Is(err, vfs.ErrUnavailable) ||
			errors.Is(err, vfs.ErrPermission) || errors.Is(err, vfs.ErrNotExist) {
			if soft == nil || errors.Is(err, vfs.ErrAuthExpired) {
				soft = err
			}
			continue
		}
		return nil, "", err
	}
	if prov.OpenAnonymous != nil {
		sess, err := s.openAnon(ctx, p, l, prov)
		return sess, Anonymous, err
	}
	if soft != nil && !errors.Is(soft, vfs.ErrNotSupported) {
		return nil, "", soft
	}
	return nil, "", apierr.Newf(apierr.CodeNotSupported, "打开%s的分享需要登录：请先添加一个已登录的%s存储（网页登录方式）", prov.Name, prov.Name)
}

// dropOnShareErr 分享本身失效或提取码问题时丢掉缓存的会话（下次重新打开）。
func (s *Service) dropOnShareErr(p *engine.Principal, l Link, via string, err error) {
	if errors.Is(err, vfs.ErrShareUnavailable) || errors.Is(err, vfs.ErrSharePassword) || errors.Is(err, vfs.ErrAuthExpired) {
		k := s.baseKey(p, l)
		k.via = via
		s.cache.drop(k)
	}
}

// ---------- 列目录 ----------

type pageKey struct{ dir, cursor string }

type pageVal struct {
	entries []vfs.ShareEntry
	next    string
}

// lister 包装一次请求里的分页读取（同一页只读一次）。
type lister struct {
	sess  vfs.ShareSession
	pages map[pageKey]pageVal
	calls int
}

func newLister(sess vfs.ShareSession) *lister {
	return &lister{sess: sess, pages: map[pageKey]pageVal{}}
}

func (l *lister) page(ctx context.Context, dir, cursor string) (pageVal, error) {
	k := pageKey{dir, cursor}
	if v, ok := l.pages[k]; ok {
		return v, nil
	}
	if err := ctx.Err(); err != nil {
		return pageVal{}, err
	}
	l.calls++
	if l.calls > maxPages {
		return pageVal{}, vfs.Errorf("share", dir, vfs.ErrTooLarge, "分页过多，请缩小范围")
	}
	es, next, err := l.sess.List(ctx, dir, cursor)
	if err != nil {
		return pageVal{}, err
	}
	if next == cursor {
		next = "" // 防驱动返回同一个游标造成死循环
	}
	v := pageVal{entries: es, next: next}
	l.pages[k] = v
	return v, nil
}

// all 列出目录全部直接子项（跟随分页）。
func (l *lister) all(ctx context.Context, dir string) ([]vfs.ShareEntry, error) {
	var out []vfs.ShareEntry
	cur := ""
	seen := map[string]bool{}
	for {
		pg, err := l.page(ctx, dir, cur)
		if err != nil {
			return nil, err
		}
		out = append(out, pg.entries...)
		if pg.next == "" || seen[pg.next] {
			return out, nil
		}
		seen[pg.next] = true
		cur = pg.next
	}
}
