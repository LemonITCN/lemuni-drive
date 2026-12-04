package local

import (
	"context"
	"encoding/binary"
	"hash/fnv"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// maxWatchEntries 是一次扫描最多检查的条目数，超过后更深的目录不再检查（避免超大目录拖垮机器）。
const maxWatchEntries = 100_000

// Watch 实现 vfs.ChangeWatcher：按间隔轮询扫描目录树，比较每个目录直接子项的（名字、大小、修改时间、类型）签名，
// 有变化的目录推送一条 Change。不引入 fsnotify 依赖，三端行为一致。
func (s *Storage) Watch(ctx context.Context) (<-chan vfs.Change, error) {
	if s.watchEvery <= 0 {
		return nil, vfs.Errorf("watch", "/", vfs.ErrNotSupported, "已关闭变更检查")
	}
	if _, err := s.getRoot(); err != nil {
		return nil, err
	}
	ch := make(chan vfs.Change, 64)
	go func() {
		defer close(ch)
		prev := s.scan(ctx)
		t := time.NewTicker(time.Duration(s.watchEvery) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			cur := s.scan(ctx)
			if cur == nil {
				continue // 根目录暂时不可用
			}
			var changed []string
			for d, sig := range cur {
				if old, ok := prev[d]; !ok || old != sig {
					changed = append(changed, d)
				}
			}
			for d := range prev {
				if _, ok := cur[d]; !ok {
					changed = append(changed, d)
				}
			}
			sort.Strings(changed)
			prev = cur
			for _, d := range changed {
				select {
				case ch <- vfs.Change{Dir: d}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch, nil
}

// scan 返回 目录 → 签名。根目录不可用时返回 nil。
func (s *Storage) scan(ctx context.Context) map[string]uint64 {
	root, err := s.getRoot()
	if err != nil {
		return nil
	}
	out := map[string]uint64{}
	budget := maxWatchEntries
	queue := []string{"/"}
	for len(queue) > 0 && budget > 0 {
		if ctx.Err() != nil {
			return out
		}
		dir := queue[0]
		queue = queue[1:]
		sig, subdirs, n := dirSignature(root, dir)
		budget -= n
		out[dir] = sig
		queue = append(queue, subdirs...)
	}
	if budget <= 0 && s.log != nil {
		s.log.Debug("本机目录变更检查超过条目上限，部分深层目录未检查", "limit", maxWatchEntries)
	}
	return out
}

func dirSignature(root *os.Root, dir string) (uint64, []string, int) {
	h := fnv.New64a()
	f, err := root.Open(rel(dir))
	if err != nil {
		return 0, nil, 1
	}
	des, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return 0, nil, 1
	}
	sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
	var subdirs []string
	var buf [17]byte
	for _, de := range des {
		name := de.Name()
		if strings.HasPrefix(name, tmpPrefix) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		h.Write([]byte(name))
		binary.LittleEndian.PutUint64(buf[0:8], uint64(info.Size()))
		binary.LittleEndian.PutUint64(buf[8:16], uint64(info.ModTime().UnixNano()))
		buf[16] = 0
		if info.IsDir() {
			buf[16] = 1
			if de.Type()&fs.ModeSymlink == 0 {
				subdirs = append(subdirs, vfs.Join(dir, name))
			}
		}
		h.Write(buf[:])
	}
	return h.Sum64(), subdirs, len(des) + 1
}
