package engine

import (
	"regexp"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 存储名与远程服务器名的规则（spec §7）：[A-Za-z0-9\p{Han}_.-]{1,64}，不区分大小写唯一。
// 另外不能以 . 开头（避免挂载后成为隐藏目录，也避开 .lemuni-trash 等内部名字）。
var nameRe = regexp.MustCompile(`^[A-Za-z0-9\p{Han}_.\-]{1,64}$`)

// ValidStorageName 校验存储名 / 远程服务器名。
func ValidStorageName(name string) error {
	if !nameRe.MatchString(name) {
		return vfs.Errorf("name", name, vfs.ErrInvalidConfig, "名字只能由字母、数字、汉字、下划线、点和短横线组成，长度 1 到 64")
	}
	if strings.HasPrefix(name, ".") {
		return vfs.Errorf("name", name, vfs.ErrInvalidConfig, "名字不能以点开头")
	}
	return nil
}

func equalFoldTrim(a, b string) bool {
	return strings.EqualFold(strings.Trim(a, "/ "), strings.Trim(b, "/ "))
}
