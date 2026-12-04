package engine

// OnClose 注册一个在引擎关闭（Close）时同步执行的回调，按注册的逆序执行，每个回调只执行一次。
// 依附在引擎上的模块（例如 internal/fileprovider 的变更日志）用它在引擎关闭前释放自己的文件与后台循环，
// 这样测试的临时目录与守护进程的正常退出都不会留下打开的数据库文件。引擎已经关闭时，回调立即执行。
func (e *Engine) OnClose(f func()) {
	if f == nil {
		return
	}
	e.hooksMu.Lock()
	if e.hooksRan {
		e.hooksMu.Unlock()
		f()
		return
	}
	e.closeHooks = append(e.closeHooks, f)
	e.hooksMu.Unlock()
}

// Done 返回引擎关闭时关闭的通道。
func (e *Engine) Done() <-chan struct{} { return e.stop }

func (e *Engine) runCloseHooks() {
	e.hooksMu.Lock()
	hs := e.closeHooks
	e.closeHooks, e.hooksRan = nil, true
	e.hooksMu.Unlock()
	for i := len(hs) - 1; i >= 0; i-- {
		hs[i]()
	}
}

// OnChange 注册一个目录变更的同步回调（参数是统一命名空间里发生变更的目录）。
// 在写操作返回给调用方之前执行，所以依赖它的模块（如 internal/fileprovider 的变更日志）在写操作之后
// 立刻查询也一定能看到这次变更；fs.changed 事件总线是异步投递的，做不到这一点。回调必须很快、不能阻塞。
func (e *Engine) OnChange(f func(dir string)) {
	if f == nil {
		return
	}
	e.hooksMu.Lock()
	e.changeHooks = append(e.changeHooks, f)
	e.hooksMu.Unlock()
}

func (e *Engine) runChangeHooks(dir string) {
	e.hooksMu.Lock()
	hs := e.changeHooks
	e.hooksMu.Unlock()
	for _, h := range hs {
		h(dir)
	}
}
