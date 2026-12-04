package engine

import (
	"context"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ---------- 事件总线 ----------

const subBuffer = 256

type subscriber struct {
	p  *Principal
	ch chan Event
}

// bus 是进程内事件总线：发布不阻塞，订阅者跟不上时丢弃（事件流只用于界面刷新，状态以接口查询为准）。
type bus struct {
	mu   sync.RWMutex
	subs map[*subscriber]struct{}
}

func newBus() *bus { return &bus{subs: map[*subscriber]struct{}{}} }

// Publish 实现 Events。
func (b *bus) Publish(ev Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for s := range b.subs {
		if !visible(s.p, ev) {
			continue
		}
		select {
		case s.ch <- ev:
		default:
		}
	}
}

// visible 判断事件对订阅者是否可见：本机所有者与管理员看全部；普通账号只看自己的事件（UserID 为 0 的系统事件不可见）。
func visible(p *Principal, ev Event) bool {
	if p == nil {
		return false
	}
	if p.owner() {
		return true
	}
	return ev.UserID != 0 && ev.UserID == p.UserID
}

// Subscribe 实现 Events。
func (b *bus) Subscribe(ctx context.Context, p *Principal) <-chan Event {
	s := &subscriber{p: p, ch: make(chan Event, subBuffer)}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		delete(b.subs, s)
		close(s.ch)
		b.mu.Unlock()
	}()
	return s.ch
}

// ---------- 审计 ----------

type auditKey struct{}

// AuditIDs 收集一次调用里写下的审计 ID（MCP 写类工具在返回里带审计 ID，spec §13.2）。
type AuditIDs struct {
	mu  sync.Mutex
	ids []int64
}

// IDs 返回已收集的审计 ID。
func (a *AuditIDs) IDs() []int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]int64(nil), a.ids...)
}

// WithAuditIDs 返回一个会收集审计 ID 的 ctx：在它上面调用的引擎操作写下的审计 ID 都记进返回的 AuditIDs。
func WithAuditIDs(ctx context.Context) (context.Context, *AuditIDs) {
	a := &AuditIDs{}
	return context.WithValue(ctx, auditKey{}, a), a
}

// auditRec 是一条要写的审计。
type auditRec struct {
	action string
	path   string
	path2  string
	size   int64
	detail map[string]any
}

// Audit 记一条审计（transfer / jobs 也用它，保证来源、账号、令牌字段一致）。
func (e *Engine) Audit(ctx context.Context, p *Principal, action, path, path2 string, size int64, err error, detail map[string]any) int64 {
	return e.audit(ctx, p, auditRec{action: action, path: path, path2: path2, size: size, detail: detail}, err)
}

func (e *Engine) audit(ctx context.Context, p *Principal, r auditRec, err error) int64 {
	if e.au == nil || p == nil {
		return 0
	}
	ent := audit.Entry{
		UserID: p.UserID, Username: p.Username, TokenID: p.TokenID, Source: string(p.Source), Action: r.action,
		Path: r.path, Path2: r.path2, Size: r.size, OK: err == nil, IP: p.IP, Detail: r.detail,
	}
	if ent.Source == "" {
		ent.Source = string(SourceLocal)
	}
	if err != nil {
		ent.Error = auditErr(err)
	}
	id, aerr := e.au.Record(ctx, ent)
	if aerr != nil {
		e.log.Warn("写审计失败", "action", r.action, "error", aerr)
		return 0
	}
	if c, ok := ctx.Value(auditKey{}).(*AuditIDs); ok {
		c.mu.Lock()
		c.ids = append(c.ids, id)
		c.mu.Unlock()
	}
	return id
}

// auditErr 是写进审计的错误文字：只用归类与驱动给人看的说明，不用底层错误（可能含地址、签名）。
func auditErr(err error) string {
	if err == nil {
		return ""
	}
	if err == context.Canceled {
		return "已取消"
	}
	return safeMsg(err)
}

// publishChanged 发目录变更事件（挂载缓存失效、界面刷新）。
func (e *Engine) publishChanged(l *loc, inner string) {
	rec := l.inst.record()
	dir := vfs.Dir(inner)
	// 目录内容变了：丢弃父目录与（目录被移动 / 删除时）它自身及子目录的列表缓存
	tree := inner
	if inner == "/" {
		tree = ""
	}
	l.inst.dirs.drop(dir, tree)
	e.runChangeHooks(l.uni(dir))
	e.bus.Publish(Event{Type: "fs.changed", UserID: rec.OwnerID, Data: map[string]any{"path": l.uni(dir)}})
}
