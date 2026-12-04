package vfs

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TrashDir 是引擎在不支持原生回收站的存储里使用的隐藏目录（spec §8.3）。List 结果里由引擎过滤。
const TrashDir = "/.lemuni-trash"

// CleanPath 校验并规范化相对存储根的路径（见 vfs.go 包注释）。
// 接受 "" 与 "/" 表示根；允许输入缺少开头的 /；拒绝 .、..、空段、反斜杠、NUL 与控制字符、非法 UTF-8。
// 多余的结尾 / 会被去掉。
func CleanPath(p string) (string, error) {
	if p == "" || p == "/" {
		return "/", nil
	}
	if !utf8.ValidString(p) {
		return "", Errorf("path", p, ErrInvalidPath, "路径不是合法的 UTF-8")
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/", nil
	}
	segs := strings.Split(p[1:], "/")
	for _, s := range segs {
		if err := checkSegment(s); err != nil {
			return "", Errorf("path", p, ErrInvalidPath, "%s", err.Error())
		}
	}
	return p, nil
}

type segErr string

func (e segErr) Error() string { return string(e) }

func checkSegment(s string) error {
	switch s {
	case "":
		return segErr("路径里有空段")
	case ".", "..":
		return segErr("路径里不能有 . 或 ..")
	}
	if len(s) > 1024 {
		return segErr("文件名过长")
	}
	for _, r := range s {
		if r == '\\' {
			return segErr("路径里不能有反斜杠")
		}
		if r == 0 || unicode.IsControl(r) {
			return segErr("路径里不能有控制字符")
		}
	}
	return nil
}

// ValidName 校验单个文件名（新建、改名时用）。
func ValidName(name string) error {
	if strings.Contains(name, "/") {
		return Errorf("name", name, ErrInvalidPath, "文件名不能包含 /")
	}
	if err := checkSegment(name); err != nil {
		return Errorf("name", name, ErrInvalidPath, "%s", err.Error())
	}
	return nil
}

// Join 拼接规范路径与相对段（段需已校验）。
func Join(dir string, elem ...string) string {
	return path.Join(append([]string{dir}, elem...)...)
}

// Dir 返回父目录（根的父目录是根）。
func Dir(p string) string { return path.Dir(p) }

// Base 返回最后一段（根返回 ""）。
func Base(p string) string {
	if p == "/" {
		return ""
	}
	return path.Base(p)
}

// IsUnder 判断 p 是否等于 root 或在 root 之下（都必须是规范路径）。
func IsUnder(p, root string) bool {
	if root == "/" {
		return true
	}
	return p == root || strings.HasPrefix(p, root+"/")
}

// IsInternal 判断路径是否属于引擎内部目录（回收站），对外列表与 MCP 不可见。
func IsInternal(p string) bool { return IsUnder(p, TrashDir) }

// HasSupplementary 判断字符串里是否有基本多文种平面以外的字符（UTF-8 四字节，如 emoji）。
func HasSupplementary(s string) bool {
	for _, r := range s {
		if r > 0xFFFF {
			return true
		}
	}
	return false
}
