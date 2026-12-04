package vfs

import (
	"fmt"
	"sort"
	"sync"
)

var (
	regMu   sync.RWMutex
	drivers = map[string]Driver{}
)

// Register 注册一个驱动；同 ID 重复注册会 panic。各驱动在自己包的 init 里调用，
// internal/drivers/all 用空白导入把全部驱动带进程序。
func Register(d Driver) {
	regMu.Lock()
	defer regMu.Unlock()
	id := d.Info().ID
	if id == "" {
		panic("vfs: driver without ID")
	}
	if _, ok := drivers[id]; ok {
		panic(fmt.Sprintf("vfs: driver %q registered twice", id))
	}
	drivers[id] = d
}

// Lookup 按 ID 查找驱动。
func Lookup(id string) (Driver, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	d, ok := drivers[id]
	return d, ok
}

// Drivers 返回全部已注册驱动（按 ID 排序）。
func Drivers() []Driver {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]Driver, 0, len(drivers))
	for _, d := range drivers {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Info().ID < out[j].Info().ID })
	return out
}

// SecretKeys 返回驱动配置里需要加密保存的键。
func (d DriverInfo) SecretKeys() []string {
	var out []string
	for _, f := range d.Fields {
		if f.Secret {
			out = append(out, f.Key)
		}
	}
	return out
}
