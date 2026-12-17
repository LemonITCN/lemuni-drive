package objfs

import (
	"context"
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 移动 / 复制：对象存储没有改名，统一用服务端复制（数据不经过本机）。
// 目录：先把源前缀下的全部对象（含占位对象）复制到目标前缀，全部成功后（移动时）再删除源对象，
// 中途失败时源数据完好，只可能在目标留下已复制的部分。

// Move 见 vfs.Mover。
func (f *FS) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return f.transfer(ctx, "move", src, dst, overwrite, true)
}

// Copy 见 vfs.Copier。
func (f *FS) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return f.transfer(ctx, "copy", src, dst, overwrite, false)
}

func (f *FS) transfer(ctx context.Context, op, src, dst string, overwrite, move bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrInvalidPath, "不能移动或复制存储根目录")
	}
	if src == dst {
		if move {
			return f.Stat(ctx, src)
		}
		return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrInvalidPath, "源与目标相同")
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrInvalidPath, "不能把目录移动或复制到它自己的子目录里")
	}
	// 源：文件优先（与 Stat 一致）。
	srcObj, err := f.b.Head(ctx, f.fileKey(src))
	srcIsFile := err == nil
	if err != nil && !notExist(err) {
		return vfs.Entry{}, f.fsErr(op, src, err)
	}
	if !srcIsFile {
		ok, _, err := f.dirExists(ctx, src)
		if err != nil {
			return vfs.Entry{}, f.fsErr(op, src, err)
		}
		if !ok {
			return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrNotExist, "文件或目录不存在")
		}
	}
	dstEnt, err := f.Stat(ctx, dst)
	dstExists := err == nil
	if err != nil && !notExist(err) {
		return vfs.Entry{}, err
	}
	if dstExists {
		if !overwrite {
			return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在")
		}
		if dstEnt.IsDir == srcIsFile {
			return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在且类型不同（文件与目录不能互相覆盖）")
		}
	}
	// 目标的父路径上不能有同名文件。
	for d := vfs.Dir(dst); d != "/"; d = vfs.Dir(d) {
		if _, err := f.b.Head(ctx, f.fileKey(d)); err == nil {
			return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrNotDir, "父路径「%s」是文件", d)
		} else if !notExist(err) {
			return vfs.Entry{}, f.fsErr(op, dst, err)
		}
	}

	if srcIsFile {
		if err := f.b.Copy(ctx, srcObj, f.fileKey(dst)); err != nil {
			return vfs.Entry{}, f.fsErr(op, src, err)
		}
		if move {
			if err := f.b.Delete(ctx, f.fileKey(src)); err != nil {
				return vfs.Entry{}, f.fsErr(op, src, err)
			}
			f.keepParent(ctx, src)
		}
		srcObj.Key = f.fileKey(dst)
		return f.fileEntry(dst, srcObj), nil
	}

	srcPrefix, dstPrefix := f.dirKey(src), f.dirKey(dst)
	if err := f.copyPrefix(ctx, srcPrefix, dstPrefix); err != nil {
		return vfs.Entry{}, f.fsErr(op, src, err)
	}
	if move {
		if _, err := f.deletePrefix(ctx, srcPrefix); err != nil {
			return vfs.Entry{}, f.fsErr(op, src, err)
		}
		f.keepParent(ctx, src)
	}
	return f.Stat(ctx, dst)
}

// copyPrefix 把 srcPrefix 下的全部对象复制到 dstPrefix 下（相对键不变），并发 Concurrency 个。
func (f *FS) copyPrefix(ctx context.Context, srcPrefix, dstPrefix string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan Object)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for i := 0; i < f.o.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for o := range jobs {
				if err := f.b.Copy(ctx, o, dstPrefix+strings.TrimPrefix(o.Key, srcPrefix)); err != nil {
					fail(err)
				}
			}
		}()
	}
	startAfter := ""
	sawMarker := false
	var listErr error
outer:
	for {
		items, more, err := f.b.List(ctx, srcPrefix, true, startAfter, maxListLimit)
		if err != nil {
			listErr = err
			break
		}
		for _, it := range items {
			startAfter = it.Key
			if !strings.HasPrefix(it.Key, srcPrefix) {
				continue
			}
			if it.Key == srcPrefix {
				sawMarker = true
			}
			select {
			case jobs <- it.Object:
			case <-ctx.Done():
				break outer
			}
		}
		if !more || len(items) == 0 {
			break
		}
	}
	close(jobs)
	wg.Wait()
	if listErr != nil {
		return listErr
	}
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !sawMarker {
		// 源是隐含目录：给目标补一个占位对象，目标目录不依赖子项存在。
		if _, err := f.b.Put(ctx, dstPrefix, BytesBody(nil, nil), PutOptions{ContentType: "application/x-directory"}); err != nil {
			return err
		}
	}
	return nil
}
