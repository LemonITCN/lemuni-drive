package transfer

import (
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// filter 是任务的文件过滤：包含 / 排除通配（作用于相对路径或文件名；** 跨目录）、大小与修改时间。
type filter struct {
	include []*regexp.Regexp
	exclude []*regexp.Regexp
	minSize int64
	maxSize int64
	after   *time.Time
	before  *time.Time
}

const maxPatterns = 64

func newFilter(spec engine.TaskSpec) (*filter, error) {
	f := &filter{minSize: spec.MinSize, maxSize: spec.MaxSize, after: spec.ModifiedAfter, before: spec.ModifiedBefore}
	if len(spec.Include) > maxPatterns || len(spec.Exclude) > maxPatterns {
		return nil, vfs.Errorf("filter", "", vfs.ErrInvalidConfig, "过滤规则最多 %d 条", maxPatterns)
	}
	for _, p := range spec.Include {
		re, err := globRegexp(p)
		if err != nil {
			return nil, err
		}
		f.include = append(f.include, re)
	}
	for _, p := range spec.Exclude {
		re, err := globRegexp(p)
		if err != nil {
			return nil, err
		}
		f.exclude = append(f.exclude, re)
	}
	return f, nil
}

// globRegexp 把通配转换成正则：** 匹配任意（含 /），* 匹配不含 / 的任意，? 匹配一个非 / 字符，[...] 原样保留。
func globRegexp(glob string) (*regexp.Regexp, error) {
	g := strings.TrimSpace(glob)
	if g == "" || len(g) > 512 {
		return nil, vfs.Errorf("filter", "", vfs.ErrInvalidConfig, "过滤规则 %q 不正确", glob)
	}
	g = strings.TrimPrefix(g, "/")
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				i++
				if i+1 < len(g) && g[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			j := strings.IndexByte(g[i:], ']')
			if j < 0 {
				return nil, vfs.Errorf("filter", "", vfs.ErrInvalidConfig, "过滤规则 %q 的方括号不完整", glob)
			}
			cls := g[i+1 : i+j]
			if strings.HasPrefix(cls, "!") {
				cls = "^" + cls[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(cls, `\`, `\\`) + "]")
			i += j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, vfs.Errorf("filter", "", vfs.ErrInvalidConfig, "过滤规则 %q 不正确", glob)
	}
	return re, nil
}

func matchAny(res []*regexp.Regexp, rel string) bool {
	base := path.Base(rel)
	for _, re := range res {
		if re.MatchString(rel) || re.MatchString(base) {
			return true
		}
	}
	return false
}

// dirExcluded 判断目录是否被排除（排除的目录不进入）。
func (f *filter) dirExcluded(rel string) bool {
	return rel != "" && matchAny(f.exclude, rel)
}

// file 判断文件是否参与传输。
func (f *filter) file(it item) bool {
	if it.Rel != "" {
		if len(f.include) > 0 && !matchAny(f.include, it.Rel) {
			return false
		}
		if matchAny(f.exclude, it.Rel) {
			return false
		}
	}
	if f.minSize > 0 && it.Size >= 0 && it.Size < f.minSize {
		return false
	}
	if f.maxSize > 0 && it.Size > f.maxSize {
		return false
	}
	if f.after != nil && (it.Mod.IsZero() || it.Mod.Before(*f.after)) {
		return false
	}
	if f.before != nil && (it.Mod.IsZero() || !it.Mod.Before(*f.before)) {
		return false
	}
	return true
}
