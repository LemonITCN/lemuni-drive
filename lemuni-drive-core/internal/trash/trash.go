// Package trash 是回收站的存储侧策略（spec §8.3），只依赖 vfs，不做权限与记录（由 internal/engine 负责）：
//
//   - native：驱动实现 vfs.Trasher 时用网盘自身的回收站；
//   - move：驱动支持 vfs.Mover 时把条目移到 /.lemuni-trash/<条目 ID>/<原路径>；
//   - copy：都不支持时（如不支持移动的对象存储）复制到同一位置后删除原条目（优先服务端 Copier，否则逐个文件读写）。
//
// 恢复与清空按记录的方法反向操作。/.lemuni-trash 由引擎在列表、搜索、MCP 里过滤，用户看不到。
package trash

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 回收方法。
const (
	MethodNative = "native"
	MethodMove   = "move"
	MethodCopy   = "copy"
)

// Putter 把数据写到存储里的某个路径（引擎传入，带暂存、哈希等兜底）。
type Putter func(ctx context.Context, p string, r io.Reader, size int64, modTime time.Time) error

// Location 返回条目在内部回收目录里的位置：/.lemuni-trash/<id><原路径>。
func Location(id, orig string) string {
	return vfs.TrashDir + "/" + id + orig
}

// itemDir 返回条目在回收目录里的根：/.lemuni-trash/<id>。
func itemDir(ref string) string {
	rest := strings.TrimPrefix(ref, vfs.TrashDir+"/")
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	return vfs.TrashDir + "/" + rest
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// Put 把 p 放进回收站，返回方法与恢复所需的引用。id 是回收站条目 ID（只能含字母数字、- 与 _）。
func Put(ctx context.Context, st vfs.Storage, p, id string, put Putter) (method, ref string, err error) {
	if p == "/" || vfs.IsInternal(p) {
		return "", "", vfs.Errorf("trash", p, vfs.ErrInvalidPath, "不能把这个路径放进回收站")
	}
	if !validID(id) {
		return "", "", vfs.Errorf("trash", p, vfs.ErrInvalidPath, "回收站条目 ID 不正确")
	}
	if t, ok := st.(vfs.Trasher); ok {
		r, err := t.Trash(ctx, p)
		if err == nil {
			return MethodNative, r, nil
		}
		if !errors.Is(err, vfs.ErrNotSupported) {
			return "", "", err
		}
	}
	loc := Location(id, p)
	if m, ok := st.(vfs.Mover); ok {
		if err := st.Mkdir(ctx, vfs.Dir(loc)); err != nil {
			return "", "", err
		}
		_, err := m.Move(ctx, p, loc, false)
		if err == nil {
			return MethodMove, loc, nil
		}
		if !errors.Is(err, vfs.ErrNotSupported) {
			_ = st.Remove(context.WithoutCancel(ctx), itemDir(loc))
			return "", "", err
		}
	}
	if err := CopyTree(ctx, st, p, loc, false, put); err != nil {
		_ = st.Remove(context.WithoutCancel(ctx), itemDir(loc))
		return "", "", err
	}
	if err := st.Remove(ctx, p); err != nil {
		_ = st.Remove(context.WithoutCancel(ctx), itemDir(loc))
		return "", "", err
	}
	return MethodCopy, loc, nil
}

// Restore 把条目恢复到 dst（通常是原路径；冲突改名时是新路径）。overwrite 为真时覆盖已存在的目标。
// native 方法由网盘自己恢复到原位置，dst 与 overwrite 不起作用。
func Restore(ctx context.Context, st vfs.Storage, method, ref, dst string, overwrite bool, put Putter) error {
	switch method {
	case MethodNative:
		t, ok := st.(vfs.Trasher)
		if !ok {
			return vfs.Errorf("restore", dst, vfs.ErrNotSupported, "该存储已不支持原生回收站")
		}
		return t.Restore(ctx, ref)
	case MethodMove, MethodCopy:
		if !vfs.IsInternal(ref) {
			return vfs.Errorf("restore", dst, vfs.ErrInvalidPath, "回收站记录不正确")
		}
		if parent := vfs.Dir(dst); parent != "/" {
			if err := st.Mkdir(ctx, parent); err != nil {
				return err
			}
		}
		moved := false
		if m, ok := st.(vfs.Mover); ok {
			_, err := m.Move(ctx, ref, dst, overwrite)
			if err == nil {
				moved = true
			} else if !errors.Is(err, vfs.ErrNotSupported) {
				return err
			}
		}
		if !moved {
			if err := CopyTree(ctx, st, ref, dst, overwrite, put); err != nil {
				return err
			}
		}
		if err := st.Remove(ctx, itemDir(ref)); err != nil && !errors.Is(err, vfs.ErrNotExist) {
			return err
		}
		return nil
	}
	return vfs.Errorf("restore", dst, vfs.ErrNotSupported, "未知的回收方法 %s", method)
}

// Purge 永久删除回收站里的条目。条目已经不存在时视为成功。
func Purge(ctx context.Context, st vfs.Storage, method, ref string) error {
	var err error
	switch method {
	case MethodNative:
		t, ok := st.(vfs.Trasher)
		if !ok {
			return vfs.Errorf("purge", "", vfs.ErrNotSupported, "该存储已不支持原生回收站")
		}
		err = t.Purge(ctx, ref)
	case MethodMove, MethodCopy:
		if !vfs.IsInternal(ref) {
			return vfs.Errorf("purge", "", vfs.ErrInvalidPath, "回收站记录不正确")
		}
		err = st.Remove(ctx, itemDir(ref))
	default:
		return vfs.Errorf("purge", "", vfs.ErrNotSupported, "未知的回收方法 %s", method)
	}
	if errors.Is(err, vfs.ErrNotExist) {
		return nil
	}
	return err
}

// CopyTree 在同一存储内递归复制 src 到 dst：优先服务端 Copier，否则逐个文件读写（put 写入）。
func CopyTree(ctx context.Context, st vfs.Storage, src, dst string, overwrite bool, put Putter) error {
	if c, ok := st.(vfs.Copier); ok {
		if parent := vfs.Dir(dst); parent != "/" {
			if err := st.Mkdir(ctx, parent); err != nil {
				return err
			}
		}
		_, err := c.Copy(ctx, src, dst, overwrite)
		if err == nil || !errors.Is(err, vfs.ErrNotSupported) {
			return err
		}
	}
	ent, err := st.Stat(ctx, src)
	if err != nil {
		return err
	}
	return copyStream(ctx, st, ent, dst, overwrite, put)
}

func copyStream(ctx context.Context, st vfs.Storage, ent vfs.Entry, dst string, overwrite bool, put Putter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ent.IsDir {
		if !overwrite {
			if _, err := st.Stat(ctx, dst); err == nil {
				return vfs.Errorf("copy", dst, vfs.ErrExist, "目标已存在")
			}
		}
		rc, err := st.Open(ctx, ent.Path, vfs.ReadOptions{Length: -1})
		if err != nil {
			return err
		}
		defer rc.Close()
		if put == nil {
			_, err = st.Put(ctx, dst, rc, vfs.PutOptions{Size: ent.Size, ModTime: ent.ModTime, Hashes: ent.Hashes, Overwrite: overwrite})
			return err
		}
		return put(ctx, dst, rc, ent.Size, ent.ModTime)
	}
	if err := st.Mkdir(ctx, dst); err != nil {
		return err
	}
	cursor := ""
	for {
		page, err := st.List(ctx, ent.Path, vfs.ListOptions{Cursor: cursor, Limit: 1000})
		if err != nil {
			return err
		}
		for _, k := range page.Entries {
			// 复制普通目录时跳过回收目录本身；从回收目录里恢复时子项当然都在回收目录里
			if vfs.IsInternal(k.Path) && !vfs.IsInternal(ent.Path) {
				continue
			}
			if err := copyStream(ctx, st, k, vfs.Join(dst, vfs.Base(k.Path)), overwrite, put); err != nil {
				return err
			}
		}
		if page.Next == "" || page.Next == cursor {
			return nil
		}
		cursor = page.Next
	}
}
