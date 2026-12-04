// Package fakedisk 是各网盘驱动接口回放测试用的内存文件树（只在测试里用）。
//
// 它只管数据：条目、ID、父子关系、回收站、内容。各驱动的模拟服务端（httptest）按真实接口的语义
// 把请求翻译成这里的操作，并按真实接口的格式返回。
package fakedisk

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("exists")
	ErrNotDir   = errors.New("not a directory")
	ErrBadMove  = errors.New("cannot move into itself")
)

// Node 是一个条目（返回值都是副本）。
type Node struct {
	ID      string
	Parent  string
	Name    string
	Dir     bool
	Data    []byte
	Created time.Time
	MTime   time.Time
	Trashed bool
	// TrashedAt 是进回收站的时间。
	TrashedAt time.Time
}

// Size 返回文件大小。
func (n Node) Size() int64 { return int64(len(n.Data)) }

// Disk 是一个网盘的内存文件树。
type Disk struct {
	mu    sync.Mutex
	Root  string
	nodes map[string]*Node
	next  int64
	seq   int64
	// AutoRename 为 true 时同名冲突自动加「(1)」后缀（模拟会自动改名的网盘），否则报 ErrExists。
	AutoRename bool
}

// New 创建只含根目录的文件树。firstID 是第一个新条目的数字 ID。
func New(root string, firstID int64) *Disk {
	d := &Disk{Root: root, nodes: map[string]*Node{}, next: firstID}
	d.nodes[root] = &Node{ID: root, Dir: true, Created: time.Now(), MTime: time.Now()}
	return d
}

func (d *Disk) newID() string {
	d.next++
	return strconv.FormatInt(d.next, 10)
}

func (d *Disk) live(id string) (*Node, bool) {
	n, ok := d.nodes[id]
	if !ok || n.Trashed || !d.reachable(n) {
		return nil, false
	}
	return n, true
}

// reachable 判断条目的祖先都没进回收站。
func (d *Disk) reachable(n *Node) bool {
	for i := 0; i < 1000 && n.ID != d.Root; i++ {
		p, ok := d.nodes[n.Parent]
		if !ok || p.Trashed {
			return false
		}
		n = p
	}
	return true
}

func (d *Disk) childLocked(parent, name string) (*Node, bool) {
	for _, n := range d.nodes {
		if n.Parent == parent && n.Name == name && !n.Trashed && n.ID != d.Root {
			return n, true
		}
	}
	return nil, false
}

// freeName 在 parent 下给出不冲突的名字（AutoRename 时加后缀，否则冲突报 ErrExists）。
func (d *Disk) freeName(parent, name string) (string, error) {
	if _, ok := d.childLocked(parent, name); !ok {
		return name, nil
	}
	if !d.AutoRename {
		return "", ErrExists
	}
	base, ext := name, ""
	if i := strings.LastIndex(name, "."); i > 0 {
		base, ext = name[:i], name[i:]
	}
	for i := 1; ; i++ {
		n := fmt.Sprintf("%s(%d)%s", base, i, ext)
		if _, ok := d.childLocked(parent, n); !ok {
			return n, nil
		}
	}
}

// Seq 返回一个不重复的序号（模拟服务端给上传任务等编号用，并发安全）。
func (d *Disk) Seq() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	return d.seq
}

// Get 返回未进回收站的条目。
func (d *Disk) Get(id string) (Node, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.live(id)
	if !ok {
		return Node{}, false
	}
	return *n, true
}

// GetAny 返回条目（包括回收站里的）。
func (d *Disk) GetAny(id string) (Node, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.nodes[id]
	if !ok {
		return Node{}, false
	}
	return *n, true
}

// Children 列出目录的子项（按名字排序）。目录不存在返回 ErrNotFound，不是目录返回 ErrNotDir。
func (d *Disk) Children(id string) ([]Node, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.live(id)
	if !ok {
		return nil, ErrNotFound
	}
	if !p.Dir {
		return nil, ErrNotDir
	}
	var out []Node
	for _, n := range d.nodes {
		if n.Parent == id && !n.Trashed && n.ID != d.Root {
			out = append(out, *n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Child 按名字找子项。
func (d *Disk) Child(parent, name string) (Node, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.childLocked(parent, name)
	if !ok {
		return Node{}, false
	}
	return *n, true
}

// Mkdir 新建目录。
func (d *Disk) Mkdir(parent, name string) (Node, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.live(parent)
	if !ok {
		return Node{}, ErrNotFound
	}
	if !p.Dir {
		return Node{}, ErrNotDir
	}
	name, err := d.freeName(parent, name)
	if err != nil {
		return Node{}, err
	}
	n := &Node{ID: d.newID(), Parent: parent, Name: name, Dir: true, Created: time.Now(), MTime: time.Now()}
	d.nodes[n.ID] = n
	return *n, nil
}

// CreateFile 新建文件。overwrite 为 true 时同名文件被替换（新 ID）。
func (d *Disk) CreateFile(parent, name string, data []byte, overwrite bool) (Node, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.live(parent)
	if !ok {
		return Node{}, ErrNotFound
	}
	if !p.Dir {
		return Node{}, ErrNotDir
	}
	if old, ok := d.childLocked(parent, name); ok && overwrite && !old.Dir {
		delete(d.nodes, old.ID)
	}
	name, err := d.freeName(parent, name)
	if err != nil {
		return Node{}, err
	}
	n := &Node{ID: d.newID(), Parent: parent, Name: name, Data: append([]byte(nil), data...), Created: time.Now(), MTime: time.Now()}
	d.nodes[n.ID] = n
	return *n, nil
}

// Rename 改名（同名冲突报 ErrExists）。
func (d *Disk) Rename(id, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.live(id)
	if !ok || id == d.Root {
		return ErrNotFound
	}
	if c, ok := d.childLocked(n.Parent, name); ok && c.ID != id {
		return ErrExists
	}
	n.Name = name
	n.MTime = time.Now()
	return nil
}

// Move 移动到目录 parent 下（同名冲突报 ErrExists）。
func (d *Disk) Move(id, parent string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.live(id)
	if !ok || id == d.Root {
		return ErrNotFound
	}
	p, ok := d.live(parent)
	if !ok {
		return ErrNotFound
	}
	if !p.Dir {
		return ErrNotDir
	}
	for cur := p; ; {
		if cur.ID == id {
			return ErrBadMove
		}
		if cur.ID == d.Root {
			break
		}
		cur = d.nodes[cur.Parent]
	}
	if c, ok := d.childLocked(parent, n.Name); ok && c.ID != id {
		return ErrExists
	}
	n.Parent = parent
	return nil
}

// Copy 深复制到目录 parent 下，返回新条目（同名冲突按 AutoRename 处理）。
func (d *Disk) Copy(id, parent string) (Node, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.live(id)
	if !ok || id == d.Root {
		return Node{}, ErrNotFound
	}
	p, ok := d.live(parent)
	if !ok {
		return Node{}, ErrNotFound
	}
	if !p.Dir {
		return Node{}, ErrNotDir
	}
	for cur := p; ; {
		if cur.ID == id {
			return Node{}, ErrBadMove
		}
		if cur.ID == d.Root {
			break
		}
		cur = d.nodes[cur.Parent]
	}
	name, err := d.freeName(parent, n.Name)
	if err != nil {
		return Node{}, err
	}
	return *d.copyLocked(n, parent, name), nil
}

func (d *Disk) copyLocked(n *Node, parent, name string) *Node {
	c := &Node{ID: d.newID(), Parent: parent, Name: name, Dir: n.Dir, Data: append([]byte(nil), n.Data...), Created: time.Now(), MTime: time.Now()}
	d.nodes[c.ID] = c
	if n.Dir {
		var kids []*Node
		for _, k := range d.nodes {
			if k.Parent == n.ID && !k.Trashed && k.ID != d.Root {
				kids = append(kids, k)
			}
		}
		for _, k := range kids {
			d.copyLocked(k, c.ID, k.Name)
		}
	}
	return c
}

// Trash 移进回收站。
func (d *Disk) Trash(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.live(id)
	if !ok || id == d.Root {
		return ErrNotFound
	}
	n.Trashed = true
	n.TrashedAt = time.Now()
	return nil
}

// Restore 从回收站恢复（原位置有同名条目时报 ErrExists）。
func (d *Disk) Restore(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.nodes[id]
	if !ok || !n.Trashed {
		return ErrNotFound
	}
	if _, ok := d.childLocked(n.Parent, n.Name); ok {
		return ErrExists
	}
	n.Trashed = false
	return nil
}

// Purge 从回收站彻底删除（连同子项）。
func (d *Disk) Purge(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, ok := d.nodes[id]
	if !ok || !n.Trashed {
		return ErrNotFound
	}
	d.deleteLocked(id)
	return nil
}

// Delete 直接彻底删除（不经回收站）。
func (d *Disk) Delete(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.live(id); !ok || id == d.Root {
		return ErrNotFound
	}
	d.deleteLocked(id)
	return nil
}

func (d *Disk) deleteLocked(id string) {
	var kids []string
	for _, k := range d.nodes {
		if k.Parent == id && k.ID != d.Root {
			kids = append(kids, k.ID)
		}
	}
	for _, k := range kids {
		d.deleteLocked(k)
	}
	delete(d.nodes, id)
}

// Trashed 列出回收站里的条目（只列顶层进回收站的那些）。
func (d *Disk) Trashed() []Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Node
	for _, n := range d.nodes {
		if n.Trashed {
			out = append(out, *n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Search 递归搜索名字包含 kw（不区分大小写）的条目。
func (d *Disk) Search(under, kw string) []Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	kw = strings.ToLower(kw)
	var out []Node
	for _, n := range d.nodes {
		if n.ID == d.Root || n.Trashed || !d.reachable(n) || !strings.Contains(strings.ToLower(n.Name), kw) {
			continue
		}
		for cur := n; cur.ID != d.Root; cur = d.nodes[cur.Parent] {
			if cur.Parent == under {
				out = append(out, *n)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Used 返回已用空间（含回收站）。
func (d *Disk) Used() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	var n int64
	for _, x := range d.nodes {
		n += int64(len(x.Data))
	}
	return n
}

// Count 返回条目总数（不含根目录与回收站）。
func (d *Disk) Count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := 0
	for _, n := range d.nodes {
		if n.ID != d.Root && !n.Trashed && d.reachable(n) {
			c++
		}
	}
	return c
}

// ServeContent 按 Range 返回文件内容。
func ServeContent(w http.ResponseWriter, r *http.Request, n Node) {
	http.ServeContent(w, r, "", n.MTime, bytes.NewReader(n.Data))
}

// Paginate 取 items[off:off+limit]，返回下一页的偏移（没有更多为 -1）。
func Paginate[T any](items []T, off, limit int) ([]T, int) {
	if off < 0 {
		off = 0
	}
	if off >= len(items) {
		return nil, -1
	}
	end := off + limit
	if limit <= 0 || end >= len(items) {
		return items[off:], -1
	}
	return items[off:end], end
}
