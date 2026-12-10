// Package daemon 装配并运行 lemuni-drive 守护进程（spec §3）：数据目录锁、元数据库、主密钥、存储引擎、
// 传输与定时任务、挂载（启动时恢复）、本机控制通道、Web 端（默认关闭），以及信号处理与正常退出。
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/config"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/jobs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mount"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// Hooks 让后续模块（MCP、OAuth、远程服务器、升级）在不改本包的情况下接进守护进程。
// 每个钩子在核心组件就绪后、开始监听前调用一次，返回 nil 表示不提供。
type Hooks struct {
	MCP         func(c *Core) http.Handler
	OAuth       func(c *Core) (handler http.Handler, bearer func(ctx context.Context, raw, ip string) (*tokens.Token, error))
	Remotes     func(c *Core) (api.RemoteManager, engine.RemoteProvider)
	Updater     func(c *Core) api.Updater
	BeforeServe func(c *Core) error
}

// Core 是装配好的核心组件，交给钩子使用。
type Core struct {
	Config   *config.Config
	Dir      datadir.Dir
	Log      *slog.Logger
	Store    *store.Store
	Audit    *audit.Log
	Auth     *auth.Service
	Tokens   *tokens.Service
	Engine   *engine.Engine
	Transfer *transfer.Manager
	Jobs     *jobs.Service
	Mounts   *mount.Manager
	API      *api.Server
	// Stop 请求守护进程正常退出。
	Stop func()
}

// Options 是 Run 的参数。
type Options struct {
	// Flags 是命令行参数（决定哪些 Web 端设置被固定，见 server.go）。
	Flags config.Flags
	// Foreground 前台运行：日志同时写标准错误，初始化令牌打印到标准错误。
	Foreground bool
	// Stderr 前台时的提示输出（默认 os.Stderr）。
	Stderr io.Writer
	Hooks  Hooks
	// Ready 在本机控制通道开始监听后回调（测试与 --detach 父进程用）。
	// 进程内嵌入模式下在接口层就绪后回调，调用方经 c.API.LocalHandler() 直接调用接口。
	Ready func(c *Core)
	// ExtraSockets 是数据目录以外另外监听的本机控制通道（Unix socket 的绝对路径，daemon --extra-socket）。
	// 与主通道同一套接口、同样核对对端 UID。macOS File Provider 扩展已改为直接连数据目录里的主 socket（扩展 entitlements 的
	// sbpl 例外，docs/desktop.md §9.2），桌面端默认不再传它；保留给开发与特殊部署用。
	// 某个额外通道监听失败只记警告，不影响守护进程启动。
	ExtraSockets []string
	// Embedded 进程内嵌入模式（手机端绑定层，spec §14.3）：不监听本机控制通道、不处理退出信号、
	// 不提供挂载；调用方经 Ready 拿到的 c.API.LocalHandler() 以本机所有者身份调用接口，取消 ctx 即停止。
	Embedded bool
}

// shutdownTimeout 是退出时等待挂载上传、连接关闭的总时限。
const shutdownTimeout = 30 * time.Second

// Run 运行守护进程，直到 ctx 结束、收到 SIGINT / SIGTERM，或经本机控制通道请求停止。
func Run(ctx context.Context, cfg *config.Config, opt Options) (err error) {
	if opt.Stderr == nil {
		opt.Stderr = os.Stderr
	}
	dir := cfg.Dir()
	if err := dir.Ensure(); err != nil {
		return err
	}
	lock, err := dir.AcquireLock()
	if err != nil {
		if errors.Is(err, datadir.ErrLocked) {
			return fmt.Errorf("%w（%s）", err, dir.Root)
		}
		return err
	}
	defer lock.Release()

	level := new(slog.LevelVar)
	level.Set(parseLevel(cfg.Log.Level))
	log, logCloser, err := newLogger(dir.LogsPath(), level, opt.Foreground)
	if err != nil {
		return fmt.Errorf("打开日志文件失败：%w", err)
	}
	defer logCloser.Close()
	log.Info("守护进程启动", "version", version.Version, "data_dir", dir.Root, "pid", os.Getpid())
	defer func() {
		if err != nil {
			log.Error("守护进程异常退出", "err", err.Error())
		} else {
			log.Info("守护进程已退出")
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sigCh := make(chan os.Signal, 2)
	if !opt.Embedded {
		// 嵌入模式下信号归宿主 App 处理
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigCh)
	}
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(cancel) }
	go func() {
		select {
		case s := <-sigCh:
			log.Info("收到退出信号", "signal", s.String())
			stop()
		case <-ctx.Done():
		}
	}()

	// ---- 主密钥与元数据库 ----
	key, created, err := crypt.LoadOrCreateKey(cfg.MasterKey, dir.MasterKeyPath())
	if err != nil {
		return err
	}
	if created {
		log.Info("已生成主密钥", "path", dir.MasterKeyPath())
	}
	box, err := crypt.New(key)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, dir.DBPath(), box)
	if err != nil {
		return err
	}
	defer st.Close()

	au := audit.New(st)
	authSvc := auth.New(st)
	authSvc.OnEvent = func(ctx context.Context, e auth.Event) {
		_, _ = au.Record(context.WithoutCancel(ctx), audit.Entry{UserID: e.UserID, Username: e.Username, Source: string(engine.SourceSystem),
			Action: audit.ActLocked, IP: e.IP, OK: true, Detail: map[string]any{"until": e.Until.UTC().Format(time.RFC3339)}})
		log.Warn("账号连续登录失败已被锁定", "user", e.Username, "until", e.Until.Format(time.RFC3339))
	}
	tok := tokens.New(st)

	if err := ensureAdmin(ctx, cfg, st, authSvc, log); err != nil {
		return err
	}

	// ---- 存储引擎、传输、定时任务、挂载 ----
	home, _ := os.UserHomeDir()
	core := &Core{Config: cfg, Dir: dir, Log: log, Store: st, Audit: au, Auth: authSvc, Tokens: tok, Stop: stop}
	var remoteMgr api.RemoteManager
	var remoteProv engine.RemoteProvider
	if opt.Hooks.Remotes != nil {
		// 远程服务器提供者要在创建引擎时注入；钩子拿到的 core.Engine 在引擎建好后才可用
		remoteMgr, remoteProv = opt.Hooks.Remotes(core)
	}
	roots := newRootsCache(st)
	eng, err := engine.New(engine.Options{Store: st, Audit: au, Log: log.With("mod", "engine"), SpoolDir: dir.SpoolPath(),
		CacheDir: filepath.Join(dir.Root, "driver-cache"), AllowedLocalRoots: roots.get, Remote: remoteProv})
	if err != nil {
		return err
	}
	tm := transfer.New(transfer.Options{Engine: eng, Log: log.With("mod", "transfer"), Revalidate: revalidator(st, tok)})
	js := jobs.New(jobs.Options{Engine: eng, Transfer: tm, Tokens: tok, Location: cfg.Location, Log: log.With("mod", "jobs")})
	core.Engine, core.Transfer, core.Jobs = eng, tm, js

	cacheMax := cfg.CacheMaxBytes
	var dbMax int64
	if err := st.GetSetting(ctx, api.SettingCacheMax, &dbMax); err == nil && dbMax > 0 {
		cacheMax = dbMax
	}
	var mounts *mount.Manager
	var merr error
	if opt.Embedded {
		merr = errors.New("进程内嵌入模式不提供挂载")
	} else {
		mounts, merr = mount.NewManager(mount.Options{FS: eng, CacheDir: cfg.Cache.Dir, CacheMaxSize: cacheMax, Logger: log.With("mod", "mount"),
			OnStatus: func(s mount.Status) {
				eng.Events().Publish(engine.Event{Type: "mount.status", Data: s})
			}})
	}
	if merr != nil {
		if !opt.Embedded {
			log.Warn("挂载功能不可用", "err", merr.Error())
		}
		mounts = nil
	}
	core.Mounts = mounts

	// ---- 接口层与 Web 端控制器 ----
	ctl := &serverCtl{cfg: cfg, flags: opt.Flags, st: st, dir: dir, log: log.With("mod", "server"), events: eng.Events(),
		announce: func(token string) {
			log.Warn("Web 端尚未初始化：请用一次性初始化令牌创建管理员（令牌保存在数据目录的 setup-token 文件里，初始化后自动删除）",
				"setup_token_file", dir.SetupTokenPath())
			if opt.Foreground {
				fmt.Fprintf(opt.Stderr, "\nLemuniDrive Web 端尚未初始化。初始化令牌：%s\n（也可以运行 lemuni-drive server status 查看）\n\n", token)
			}
		}}
	apiOpt := api.Options{Dir: dir, Store: st, Engine: eng, Auth: authSvc, Tokens: tok, Audit: au, Tasks: tm, Jobs: js, Mounts: mounts,
		Server: ctl, Remotes: remoteMgr, Home: home, Log: log.With("mod", "api"), Shutdown: stop,
		OnSettings: func(keys []string) {
			for _, k := range keys {
				switch k {
				case api.SettingLogLevel:
					if v := settingLevel(context.Background(), st); v != "" {
						level.Set(parseLevel(v))
					}
				case api.SettingLocalRoots:
					roots.reset()
				}
			}
		}}
	if opt.Hooks.Updater != nil {
		apiOpt.Updater = opt.Hooks.Updater(core)
	}
	if opt.Hooks.OAuth != nil {
		apiOpt.OAuth, apiOpt.OAuthBearer = opt.Hooks.OAuth(core)
	}
	srv := api.New(apiOpt)
	ctl.api = srv
	core.API = srv
	if opt.Hooks.MCP != nil {
		// MCP 处理器可以使用 core.API（例如本机默认 AI 权限），所以在接口层建好之后再注入
		srv.SetMCP(opt.Hooks.MCP(core))
	}
	if v := settingLevel(ctx, st); v != "" {
		level.Set(parseLevel(v))
	}

	// 先启动后台组件（任务续跑、定时任务），再开放接口
	if err := tm.Start(ctx); err != nil {
		return fmt.Errorf("恢复传输任务失败：%w", err)
	}
	if err := js.Start(ctx); err != nil {
		tm.Close()
		return fmt.Errorf("启动定时任务失败：%w", err)
	}
	if opt.Hooks.BeforeServe != nil {
		if err := opt.Hooks.BeforeServe(core); err != nil {
			js.Close()
			tm.Close()
			return err
		}
	}

	var bg sync.WaitGroup
	goBG := func(f func()) {
		bg.Add(1)
		go func() { defer bg.Done(); f() }()
	}
	goBG(func() { eng.Run(ctx) })
	goBG(func() { au.RunPrune(ctx) })
	goBG(func() { st.RunSnapshots(ctx, dir.SnapshotsPath(), log) })
	goBG(func() { hourly(ctx, func() { _ = authSvc.Cleanup(ctx); _, _ = srv.CleanupUploads(ctx) }) })
	goBG(func() { srv.RestoreMounts(ctx) })

	// ---- 本机控制通道（嵌入模式不监听，调用方进程内调用 LocalHandler） ----
	var ln *localctl.Listener
	var local *http.Server
	var extra []*localctl.Listener
	if !opt.Embedded {
		ln, err = localctl.Listen(dir, log)
		if err != nil {
			cancel()
			bg.Wait()
			js.Close()
			tm.Close()
			return err
		}
		local = localctl.NewServer(srv.LocalHandler(), log)
		goBG(func() {
			if err := local.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				log.Error("本机控制通道异常退出", "err", err.Error())
				stop()
			}
		})
		log.Info("本机控制通道已就绪", "address", ln.Address())
		extra = listenExtra(opt.ExtraSockets, ln.Address(), log)
		for _, x := range extra {
			goBG(func() {
				if err := local.Serve(x); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
					log.Warn("额外的本机控制通道异常退出", "address", x.Address(), "err", err.Error())
				}
			})
		}
	}

	// ---- 本机播放端口：只听 127.0.0.1、随机端口，只提供 /play/*（令牌即授权）。
	// 原生播放器只认 http 地址，连不上本机控制通道（unix socket / 命名管道 / 进程内调用）。
	var playSrv *http.Server
	if pl, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		log.Warn("本机播放端口不可用，在线播放只能走 Web 端", "err", err.Error())
	} else {
		playSrv = &http.Server{Handler: srv.PlayHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		srv.SetPlayBase("http://" + pl.Addr().String())
		goBG(func() {
			if err := playSrv.Serve(pl); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				log.Warn("本机播放端口异常退出", "err", err.Error())
			}
		})
		log.Info("本机播放端口已就绪", "address", pl.Addr().String())
	}

	// ---- Web 端（默认关闭） ----
	ctl.start(ctx)

	if opt.Ready != nil {
		opt.Ready(core)
	}

	<-ctx.Done()
	log.Info("正在退出")

	// ---- 正常退出：停止接收新请求 → 停任务 → 卸载挂载 → 关闭引擎 → 写快照 ----
	sctx, scancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer scancel()
	ctl.stop(sctx)
	if playSrv != nil {
		_ = playSrv.Close()
	}
	if local != nil {
		lctx, lcancel := context.WithTimeout(sctx, 3*time.Second)
		if err := local.Shutdown(lctx); err != nil {
			_ = local.Close()
		}
		lcancel()
		_ = ln.Close()
	}
	for _, x := range extra {
		_ = x.Close()
	}
	js.Close()
	tm.Close()
	if mounts != nil {
		if err := mounts.Close(sctx); err != nil {
			log.Warn("卸载挂载时出错（未上传完的文件下次挂载时继续上传）", "err", err.Error())
		}
	}
	bg.Wait()
	_ = eng.Close()
	if _, err := st.Snapshot(sctx, dir.SnapshotsPath(), 3); err != nil {
		log.Warn("退出前写快照失败", "err", err.Error())
	}
	return nil
}

// listenExtra 监听额外的本机控制通道（去掉空路径、重复路径与主通道本身）；失败的只记警告。
func listenExtra(paths []string, main string, log *slog.Logger) []*localctl.Listener {
	var out []*localctl.Listener
	seen := map[string]bool{filepath.Clean(main): true}
	for _, p := range paths {
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		x, err := localctl.ListenPath(p, log)
		if err != nil {
			log.Warn("额外的本机控制通道监听失败", "address", p, "err", err.Error())
			continue
		}
		log.Info("额外的本机控制通道已就绪", "address", x.Address())
		out = append(out, x)
	}
	return out
}

// ensureAdmin 按 LEMUNI_ADMIN_USERNAME / LEMUNI_ADMIN_PASSWORD 在首次启动时创建管理员（spec §10.3）。
// 两步验证在首次网络登录时强制绑定。
func ensureAdmin(ctx context.Context, cfg *config.Config, st *store.Store, a *auth.Service, log *slog.Logger) error {
	if cfg.AdminUsername == "" {
		return nil
	}
	has, err := st.HasAdmin(ctx)
	if err != nil || has {
		return err
	}
	u, err := a.CreateUser(ctx, cfg.AdminUsername, cfg.AdminPassword, true)
	if err != nil {
		return fmt.Errorf("按环境变量创建管理员失败：%w", err)
	}
	log.Info("已按环境变量创建管理员（首次登录时必须绑定两步验证）", "username", u.Username)
	return nil
}

func settingLevel(ctx context.Context, st *store.Store) string {
	var v string
	_ = st.GetSetting(ctx, api.SettingLogLevel, &v)
	return v
}

// hourly 每小时执行一次 f（启动后先执行一次）。
func hourly(ctx context.Context, f func()) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	f()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f()
		}
	}
}

// rootsCache 缓存 local 驱动允许的根目录（设置修改时 reset）。
type rootsCache struct {
	st    *store.Store
	mu    sync.Mutex
	at    time.Time
	roots []string
}

func newRootsCache(st *store.Store) *rootsCache { return &rootsCache{st: st} }

func (c *rootsCache) get() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) > 30*time.Second {
		c.roots = api.LocalRoots(context.Background(), c.st)
		c.at = time.Now()
	}
	return append([]string(nil), c.roots...)
}

func (c *rootsCache) reset() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

// revalidator 在守护进程重启后续跑传输任务前重新核对创建者身份：账号仍可用、令牌未吊销（spec §8.2）。
func revalidator(st *store.Store, tok *tokens.Service) func(ctx context.Context, snap *engine.Principal) (*engine.Principal, error) {
	return func(ctx context.Context, snap *engine.Principal) (*engine.Principal, error) {
		if snap == nil {
			return nil, errors.New("任务缺少身份")
		}
		p := *snap
		if snap.TokenID != 0 {
			t, err := tok.Grant(ctx, snap.TokenID, "")
			if err != nil {
				return nil, fmt.Errorf("创建任务的令牌已失效")
			}
			sc := t.Scope
			p.Token = &sc
		}
		if p.LocalOwner || p.UserID == 0 {
			return &p, nil
		}
		u, err := st.UserByID(ctx, p.UserID)
		if err != nil || u.Disabled {
			return nil, fmt.Errorf("创建任务的账号已停用或删除")
		}
		p.IsAdmin, p.Username = u.IsAdmin, u.Username
		return &p, nil
	}
}
