package engine

import (
	"context"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Play 取网盘转码后的在线播放流（驱动实现 vfs.Player 时，id 的含义见 vfs.Player）。只读权限即可。
func (e *Engine) Play(ctx context.Context, p *Principal, path, id string) ([]vfs.PlayStream, Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermRead)
	if err != nil {
		return nil, Entry{}, err
	}
	st, err := l.storage(ctx)
	if err != nil {
		return nil, Entry{}, err
	}
	ve, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return nil, Entry{}, err
	}
	if ve.IsDir {
		return nil, Entry{}, vfs.Errorf("play", l.uni(l.inner), vfs.ErrIsDir, "是目录")
	}
	pl, ok := st.(vfs.Player)
	if !ok {
		return nil, l.toEntry(ve), vfs.Errorf("play", l.uni(l.inner), vfs.ErrNotSupported, "该存储没有在线播放")
	}
	list, err := pl.Play(ctx, l.inner, id)
	l.inst.noteErr(err)
	return list, l.toEntry(ve), err
}

// Thumbnail 取网盘生成的缩略图地址（驱动实现 vfs.Thumbnailer 时），同时返回条目（调用方按修改时间与大小做缓存键）。
func (e *Engine) Thumbnail(ctx context.Context, p *Principal, path string, size int) (vfs.Link, Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return vfs.Link{}, Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermRead)
	if err != nil {
		return vfs.Link{}, Entry{}, err
	}
	st, err := l.storage(ctx)
	if err != nil {
		return vfs.Link{}, Entry{}, err
	}
	ve, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return vfs.Link{}, Entry{}, err
	}
	if ve.IsDir {
		return vfs.Link{}, l.toEntry(ve), vfs.Errorf("thumbnail", l.uni(l.inner), vfs.ErrIsDir, "是目录")
	}
	tn, ok := st.(vfs.Thumbnailer)
	if !ok {
		return vfs.Link{}, l.toEntry(ve), vfs.Errorf("thumbnail", l.uni(l.inner), vfs.ErrNotSupported, "该存储没有缩略图")
	}
	link, err := tn.Thumbnail(ctx, l.inner, size)
	l.inst.noteErr(err)
	return link, l.toEntry(ve), err
}
