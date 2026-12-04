package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// EventUpdateAvailable 是发现新版本时发出的事件类型（spec §15.3）。
const EventUpdateAvailable = "update.available"

// CheckInterval 是守护进程自动检查新版本的间隔（spec §16：每天一次）。
const CheckInterval = 24 * time.Hour

func userAgent() string {
	return "lemuni-drive/" + version.Version + " (" + runtime.GOOS + "; " + runtime.GOARCH + ")"
}

// Settings 读取升级相关设置（设置表里的 update.check / update.auto）。
type Settings interface {
	GetSetting(ctx context.Context, key string, out any) error
}

// ManagerOptions 是 Manager 的依赖。
type ManagerOptions struct {
	Updater *Updater
	// Settings 读设置；为 nil 时按默认（检查开、自动升级关）。
	Settings Settings
	// Events 发 update.available 事件，可为 nil。
	Events engine.Events
	// CheckEnabled 是配置文件 / 环境变量里的 update.check（LEMUNI_UPDATE_CHECK）；为假时不自动检查。
	CheckEnabled bool
	// InDocker 为真时不自升级（提示拉取新镜像）。
	InDocker bool
	// DataDir 是数据目录（ModeDetach 重启时交给 relaunch 进程）。
	DataDir string
	// DaemonArgs 是当前守护进程的启动参数（不含程序名，如 ["daemon", "--data", "/x"]），重启后原样使用。
	DaemonArgs []string
	// Shutdown 让守护进程正常退出（daemon.Core.Stop）。
	Shutdown func()
	Log      *slog.Logger
	// RestartDelay 是 Apply 返回后多久开始重启（让接口响应先送达），默认 1 秒。
	RestartDelay time.Duration
}

// Manager 实现 api.Updater：缓存检查结果、每天自动检查、发事件、升级后平滑重启守护进程。
type Manager struct {
	opt ManagerOptions

	mu        sync.Mutex
	notified  string // 已经发过 update.available 的版本
	installed string // 已安装、等待重启的版本
}

var _ api.Updater = (*Manager)(nil)

// NewManager 创建 Manager。
func NewManager(opt ManagerOptions) *Manager {
	if opt.Updater == nil {
		opt.Updater = New()
	}
	if opt.Log == nil {
		opt.Log = slog.Default()
	}
	if opt.RestartDelay <= 0 {
		opt.RestartDelay = time.Second
	}
	return &Manager{opt: opt}
}

func (m *Manager) setting(ctx context.Context, key string, def bool) bool {
	if m.opt.Settings == nil {
		return def
	}
	v := def
	if err := m.opt.Settings.GetSetting(ctx, key, &v); err != nil {
		return def
	}
	return v
}

// 设置键与 internal/api 一致。
const (
	settingCheck = api.SettingUpdateCheck
	settingAuto  = api.SettingAutoUpdate
)

// Info 返回最近一次检查的结果（不联网）。
func (m *Manager) Info(ctx context.Context) api.UpdateInfo {
	rel, at, err := m.opt.Updater.Cached()
	return m.view(ctx, rel, at, err)
}

func (m *Manager) view(ctx context.Context, rel *Release, at time.Time, err error) api.UpdateInfo {
	u := m.opt.Updater
	m.mu.Lock()
	installed := m.installed
	m.mu.Unlock()
	info := api.UpdateInfo{Current: u.Current, AutoUpdate: m.setting(ctx, settingAuto, false), Applying: u.Applying() || installed != ""}
	if !at.IsZero() {
		t := at.UTC()
		info.CheckedAt = &t
	}
	if err != nil {
		info.Error = err.Error()
	}
	if rel != nil {
		info.Latest = rel.Version
		info.Notes = rel.Notes
		info.URL = rel.URL
		if !rel.PublishedAt.IsZero() {
			t := rel.PublishedAt.UTC()
			info.PublishedAt = &t
		}
		info.Available = u.Newer(rel)
	}
	return info
}

// Check 立即联网检查；有新版本时发 update.available 事件（每个版本只发一次）。
func (m *Manager) Check(ctx context.Context) (api.UpdateInfo, error) {
	rel, err := m.opt.Updater.Check(ctx)
	_, at, _ := m.opt.Updater.Cached()
	info := m.view(ctx, rel, at, err)
	if err != nil {
		return info, apierr.New(apierr.CodeUnavailable, err.Error())
	}
	if info.Available {
		m.notify(info)
	}
	return info, nil
}

func (m *Manager) notify(info api.UpdateInfo) {
	m.mu.Lock()
	first := m.notified != info.Latest
	m.notified = info.Latest
	m.mu.Unlock()
	if first && m.opt.Events != nil {
		m.opt.Events.Publish(engine.Event{Type: EventUpdateAvailable, Data: info})
	}
	if first {
		m.opt.Log.Info("发现新版本", "current", info.Current, "latest", info.Latest)
	}
}

// Preflight 检查本机能不能在线升级（Docker、桌面客户端内核、平台、可执行文件目录可写）。
func (m *Manager) Preflight() error {
	u := m.opt.Updater
	if m.opt.InDocker {
		return apierr.New(apierr.CodeNotSupported, "Docker 部署不在容器里自升级，请拉取新镜像后重建容器（docker pull ghcr.io/lemonitcn/lemuni-drive）")
	}
	if !Supported(u.GOOS, u.GOARCH) {
		return apierr.New(apierr.CodeNotSupported, "当前平台没有官方发布包，请从源码构建新版本")
	}
	exe, err := u.Executable()
	if err != nil {
		return apierr.New(apierr.CodeUnavailable, "找不到当前可执行文件")
	}
	if base := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe"); base == "lemuni-drive-core" {
		return apierr.New(apierr.CodeNotSupported, "这是桌面客户端自带的内核，请通过桌面客户端整包升级")
	}
	if err := u.CanReplace(); err != nil {
		return apierr.New(apierr.CodeForbidden, err.Error())
	}
	return nil
}

// Apply 检查最新版、下载、校验签名并替换程序，然后安排守护进程平滑重启。
func (m *Manager) Apply(ctx context.Context) (api.UpdateInfo, error) {
	if err := m.Preflight(); err != nil {
		return m.Info(ctx), err
	}
	m.mu.Lock()
	installed := m.installed
	m.mu.Unlock()
	if installed != "" {
		return m.Info(ctx), apierr.New(apierr.CodeConflict, "新版本 "+installed+" 已经安装，正在等待守护进程重启")
	}
	u := m.opt.Updater
	rel, err := u.Check(ctx)
	if err != nil {
		return m.Info(ctx), apierr.New(apierr.CodeUnavailable, err.Error())
	}
	if rel == nil {
		return m.Info(ctx), apierr.New(apierr.CodeNotFound, ErrNoRelease.Error())
	}
	if !u.Newer(rel) {
		return m.Info(ctx), apierr.New(apierr.CodeConflict, "已经是最新版本 "+u.Current)
	}
	// 下载与替换不跟随请求的 ctx（接口连接断开不应留下半截升级），最多 30 分钟。
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Minute)
	defer cancel()
	res, err := u.Apply(actx, rel)
	if err != nil {
		switch {
		case errors.Is(err, ErrBusy):
			return m.Info(ctx), apierr.New(apierr.CodeConflict, err.Error())
		case errors.Is(err, ErrBadSignature), errors.Is(err, ErrChecksum):
			m.opt.Log.Error("升级包校验失败，已拒绝", "version", rel.Version, "err", err.Error())
			return m.Info(ctx), apierr.New(apierr.CodeForbidden, err.Error())
		}
		return m.Info(ctx), apierr.New(apierr.CodeUnavailable, err.Error())
	}
	m.mu.Lock()
	m.installed = res.To
	m.mu.Unlock()
	m.opt.Log.Info("已安装新版本，守护进程即将重启", "from", res.From, "to", res.To)
	info := m.Info(ctx)
	info.Applying = true
	go func() {
		time.Sleep(m.opt.RestartDelay)
		if err := RequestRestart(m.plan(res.Exe)); err != nil {
			m.opt.Log.Error("新版本已安装，但自动重启失败，请手动重启守护进程", "err", err.Error())
		}
	}()
	return info, nil
}

// plan 生成重启计划。
func (m *Manager) plan(exe string) RestartPlan {
	args := m.opt.DaemonArgs
	if len(args) == 0 || args[0] != "daemon" {
		args = []string{"daemon"}
		if m.opt.DataDir != "" {
			args = append(args, "--data", m.opt.DataDir)
		}
	}
	relaunch := []string{"update", "relaunch"}
	if m.opt.DataDir != "" {
		relaunch = append(relaunch, "--data", m.opt.DataDir)
	}
	relaunch = append(relaunch, "--")
	relaunch = append(relaunch, args...)
	scm := []string{"service", "restart", "--system"}
	if m.opt.DataDir != "" {
		scm = append(scm, "--data", m.opt.DataDir)
	}
	return RestartPlan{Exe: exe, Shutdown: m.opt.Shutdown, RelaunchArgs: relaunch, SCMArgs: scm}
}

// Run 每天检查一次新版本（启动后先随机等 1～10 分钟，避免大量实例同时请求），直到 ctx 结束。
// 设置里打开了自动升级时，发现新版本后直接升级（Docker 除外）。
func (m *Manager) Run(ctx context.Context) {
	m.opt.Updater.CleanupOld()
	if !m.opt.CheckEnabled {
		return
	}
	wait := time.Minute + time.Duration(rand.Int64N(int64(9*time.Minute)))
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = CheckInterval
		m.tick(ctx)
	}
}

// tick 执行一次自动检查（Run 调用；测试直接调用）。
func (m *Manager) tick(ctx context.Context) {
	if !m.setting(ctx, settingCheck, true) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	info, err := m.Check(cctx)
	cancel()
	if err != nil {
		m.opt.Log.Warn("检查新版本失败", "err", err.Error())
		return
	}
	if !info.Available || !m.setting(ctx, settingAuto, false) {
		return
	}
	if err := m.Preflight(); err != nil {
		m.opt.Log.Warn("已打开自动升级，但本机不能在线升级", "err", err.Error())
		return
	}
	if _, err := m.Apply(ctx); err != nil {
		m.opt.Log.Error("自动升级失败", "err", fmt.Sprint(err))
	}
}
