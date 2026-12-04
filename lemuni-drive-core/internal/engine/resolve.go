package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// loc 是统一路径解析后的位置：某个存储实例里的某个路径。
type loc struct {
	inst   *instance
	prefix string // 统一路径前缀："/存储名" 或 "/服务器名/存储名"（规范大小写）
	name   string // 条目里的 storage 字段："存储名" 或 "服务器名/存储名"
	inner  string // 存储内路径
}

func (l *loc) uni(inner string) string {
	if inner == "/" {
		return l.prefix
	}
	return l.prefix + inner
}

func (l *loc) at(inner string) *loc {
	c := *l
	c.inner = inner
	return &c
}

// writable 检查存储是否允许写入。
func (l *loc) writable() error {
	rec := l.inst.record()
	if rec.ReadOnly || l.inst.features().ReadOnly {
		return vfs.Errorf("perm", l.uni(l.inner), vfs.ErrPermission, "存储是只读的")
	}
	return nil
}

func (l *loc) storage(ctx context.Context) (vfs.Storage, error) { return l.inst.storage(ctx) }

// resolved 是一次解析的结果：根目录、远程服务器目录或存储内位置三者之一。
type resolved struct {
	path   string        // 规范统一路径
	root   bool          // "/"
	remote *store.Remote // "/服务器名"
	loc    *loc
}

// cleanUni 校验统一路径。
func cleanUni(p string) (string, error) {
	p = strings.TrimSpace(p)
	return vfs.CleanPath(p)
}

// resolve 解析统一路径。存储 / 服务器不存在时返回 ErrNotExist。
func (e *Engine) resolve(ctx context.Context, path string) (*resolved, error) {
	p, err := cleanUni(path)
	if err != nil {
		return nil, err
	}
	if p == "/" {
		return &resolved{path: "/", root: true}, nil
	}
	first, rest := splitFirst(p)
	rec, err := e.recordByName(ctx, first)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		in, err := e.instanceFor(rec)
		if err != nil {
			return nil, err
		}
		inner := rest
		if inner == "" {
			inner = "/"
		}
		l := &loc{inst: in, prefix: "/" + rec.Name, name: rec.Name, inner: inner}
		return &resolved{path: l.uni(inner), loc: l}, nil
	}
	rem, err := e.st.RemoteByName(ctx, first)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, vfs.Errorf("resolve", p, vfs.ErrNotExist, "路径不存在")
		}
		return nil, err
	}
	if rest == "" {
		return &resolved{path: "/" + rem.Name, remote: rem}, nil
	}
	if e.opt.Remote == nil {
		return nil, vfs.Errorf("resolve", p, vfs.ErrUnavailable, "远程服务器功能不可用")
	}
	sname, srest := splitFirst(rest)
	list, err := e.opt.Remote.Storages(ctx, rem.ID)
	if err != nil {
		return nil, err
	}
	for _, rs := range list {
		if !strings.EqualFold(rs.Name, sname) {
			continue
		}
		in, err := e.remoteInstance(ctx, rem, rs)
		if err != nil {
			return nil, err
		}
		inner := srest
		if inner == "" {
			inner = "/"
		}
		l := &loc{inst: in, prefix: "/" + rem.Name + "/" + rs.Name, name: rem.Name + "/" + rs.Name, inner: inner}
		return &resolved{path: l.uni(inner), loc: l}, nil
	}
	return nil, vfs.Errorf("resolve", p, vfs.ErrNotExist, "路径不存在")
}

// locate 解析到存储内位置并检查权限。根目录与远程服务器目录不是存储内位置，报 invalid_path。
// 内部目录（回收站）对外不可见。
func (e *Engine) locate(ctx context.Context, a *access, path string, need Perm) (*loc, error) {
	r, err := e.resolve(ctx, path)
	if err != nil {
		return nil, err
	}
	if r.loc == nil {
		if r.root || (r.remote != nil && a.remoteVisible(r.path)) {
			return nil, vfs.Errorf("resolve", r.path, vfs.ErrInvalidPath, "这里不是存储内的路径")
		}
		return nil, vfs.Errorf("resolve", r.path, vfs.ErrNotExist, "路径不存在")
	}
	if vfs.IsInternal(r.loc.inner) {
		return nil, vfs.Errorf("resolve", r.path, vfs.ErrNotExist, "路径不存在")
	}
	if err := a.check(r.loc, need); err != nil {
		return nil, err
	}
	if st, _ := r.loc.inst.statusOf(); st == "disabled" {
		return nil, vfs.Errorf("resolve", r.path, vfs.ErrUnavailable, "存储已停用")
	}
	return r.loc, nil
}

// toEntry 把驱动条目换成统一命名空间条目。
func (l *loc) toEntry(ve vfs.Entry) Entry {
	inner := ve.Path
	if inner == "" {
		inner = l.inner
	}
	ve.Path = l.uni(inner)
	if inner == "/" {
		ve.Name = l.prefix[strings.LastIndexByte(l.prefix, '/')+1:]
		ve.IsDir = true
	}
	return Entry{Entry: ve, Storage: l.name}
}

// checkName 按驱动特性校验文件名。
func (l *loc) checkName(name string) error {
	if err := vfs.ValidName(name); err != nil {
		return err
	}
	f := l.inst.features()
	max := f.NameMaxLen
	if max <= 0 {
		max = 255
	}
	if len(name) > max {
		return vfs.Errorf("name", name, vfs.ErrInvalidPath, "文件名过长（该存储最多 %d 字节）", max)
	}
	if f.ForbiddenChars != "" && strings.ContainsAny(name, f.ForbiddenChars) {
		return vfs.Errorf("name", name, vfs.ErrInvalidPath, "文件名里不能有这些字符：%s", f.ForbiddenChars)
	}
	if f.NoTrailingDotSpace && (strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ")) {
		return vfs.Errorf("name", name, vfs.ErrInvalidPath, "该存储的文件名不能以点或空格结尾")
	}
	if f.NoSupplementaryChars && vfs.HasSupplementary(name) {
		return vfs.Errorf("name", name, vfs.ErrInvalidPath, "该存储的文件名不能包含 emoji 等特殊字符")
	}
	if strings.EqualFold(name, strings.TrimPrefix(vfs.TrashDir, "/")) {
		return vfs.Errorf("name", name, vfs.ErrInvalidPath, "这个名字是系统保留的")
	}
	return nil
}

// checkWritePath 检查要新建 / 写入的存储内路径：不能是存储根，各段名字合法。
func (l *loc) checkWritePath() error {
	if l.inner == "/" {
		return vfs.Errorf("write", l.uni(l.inner), vfs.ErrInvalidPath, "不能对存储根目录做这个操作")
	}
	for _, seg := range strings.Split(strings.TrimPrefix(l.inner, "/"), "/") {
		if err := l.checkName(seg); err != nil {
			return err
		}
	}
	return nil
}
