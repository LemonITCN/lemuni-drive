package selfupdate

import (
	"errors"
	"sync"
	"sync/atomic"
)

// 升级后的平滑重启。可执行文件已经替换好，接下来要让新程序接管，同时保证旧守护进程先正常退出
// （卸载挂载并上传完缓存、停任务、写快照、释放数据目录锁）；新守护进程启动时恢复挂载与传输任务。
//
//   - 以开机自启服务运行（lemuni-drive service run，Unix 的 launchd / systemd）：ModeServiceExec。
//     守护进程正常退出后，service run 调 Reexec 用 execve 原地换成新程序（进程号不变，服务管理器不会误判）。
//   - Windows 服务：ModeServiceSCM。拉起一个独立的「lemuni-drive service restart --system」进程，
//     由它经服务控制管理器停止本服务（正常退出）再启动（运行的就是新程序）。
//   - 其他（daemon --detach 或前台运行）：ModeDetach。先拉起一个独立的「lemuni-drive update relaunch」进程，
//     它等旧守护进程释放数据目录锁后，以原参数在后台启动新守护进程；然后旧守护进程正常退出。

// Mode 是守护进程的运行方式，决定升级后怎么重启。
type Mode int32

const (
	// ModeDetach 由 daemon --detach 或前台运行（默认）。
	ModeDetach Mode = iota
	// ModeServiceExec 由 Unix 服务管理器运行，退出后原地 execve。
	ModeServiceExec
	// ModeServiceSCM 由 Windows 服务控制管理器运行。
	ModeServiceSCM
)

var (
	mode       atomic.Int32
	pending    atomic.Bool
	restartExe atomic.Value // string
	spawnMu    sync.Mutex
	// spawn 启动独立进程（测试可替换）。
	spawn = SpawnDetached
)

// SetMode 登记当前守护进程的运行方式（service run 在启动守护进程前调用）。
func SetMode(m Mode) { mode.Store(int32(m)) }

// CurrentMode 返回登记的运行方式。
func CurrentMode() Mode { return Mode(mode.Load()) }

// RestartPending 是否已请求「退出后以新程序原地重新启动」（service run 据此决定是否调用 Reexec）。
func RestartPending() bool { return pending.Load() }

// RestartPlan 是一次重启需要的信息。
type RestartPlan struct {
	// Exe 是新程序（已替换好的可执行文件）。
	Exe string
	// Shutdown 让当前守护进程开始正常退出。
	Shutdown func()
	// RelaunchArgs 是 ModeDetach 下拉起的独立进程参数（如 update relaunch …）。
	RelaunchArgs []string
	// SCMArgs 是 ModeServiceSCM 下拉起的独立进程参数（如 service restart --system）。
	SCMArgs []string
}

// RequestRestart 按运行方式安排以新程序重启。调用后守护进程会开始正常退出。
func RequestRestart(p RestartPlan) error {
	if p.Exe == "" {
		return errors.New("缺少可执行文件路径")
	}
	spawnMu.Lock()
	sp := spawn
	spawnMu.Unlock()
	restartExe.Store(p.Exe)
	switch CurrentMode() {
	case ModeServiceExec:
		pending.Store(true)
	case ModeServiceSCM:
		return sp(p.Exe, p.SCMArgs...)
	default:
		if err := sp(p.Exe, p.RelaunchArgs...); err != nil {
			return err
		}
	}
	if p.Shutdown != nil {
		p.Shutdown()
	}
	return nil
}

// Reexec 在守护进程正常退出后启动新程序：Unix 上 execve 原地替换（不返回），Windows 上以相同参数启动新进程后返回。
func Reexec() error {
	exe, _ := restartExe.Load().(string)
	if exe == "" {
		return errors.New("没有请求过重启")
	}
	return reexec(exe)
}
