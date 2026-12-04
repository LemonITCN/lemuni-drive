package mcpserver

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 文件工具：list_dir、stat、tree、find、read_file、write_file、edit_file、append_file、mkdir、rename、move、copy、
// delete、hash_file、get_download_link、create_share_link、list_shares、cancel_share。

const (
	// maxListAll 是 list_dir 排序 / 过滤时一次读入的目录条目上限（spec §12.5）。
	maxListAll = 100_000
	// maxLineScan 按行读取时最多扫描的字节数（之后请改用字节区间）。
	maxLineScan = 512 << 20
)

func fsTools() []*tool {
	return []*tool{
		{
			name: "list_dir", title: "列目录", readOnly: true,
			zh: "列出目录的直接子项（文件与子目录：名字、路径、大小、修改时间、已知哈希）。根目录 / 列出全部存储与远程服务器。" +
				"支持分页（cursor / next_cursor）、排序（sort、order）与过滤（name 通配、type）；排序或过滤时会先读完整个目录（最多 10 万项）。",
			en: "List the direct children of a directory (name, path, size, mod time, known hashes). / lists all storages and remote servers. " +
				"Paginated (cursor / next_cursor), sortable (sort, order) and filterable (name glob, type); sorting or filtering reads the whole directory first (up to 100k entries).",
			schema: obj(props{
				"path":    pPath("目录"),
				"limit":   pLimit(200, 1000),
				"cursor":  pCursor,
				"sort":    enum(d("排序字段（不传为存储的原始顺序）", "sort key (omit for the storage's natural order)"), "name", "size", "mod_time", "type"),
				"order":   enum(d("排序方向", "sort direction"), "asc", "desc"),
				"name":    str(d("名字通配过滤（* ?，不区分大小写），如 *.log", "name glob filter (* ?, case-insensitive), e.g. *.log")),
				"type":    enum(d("只列文件或只列目录", "only files or only directories"), "file", "dir"),
				"refresh": boolean(d("跳过驱动的目录缓存", "bypass the driver's listing cache")),
			}, "path"),
			run: listDir,
		},
		{
			name: "stat", title: "查看条目", readOnly: true,
			zh:     "查看一个文件或目录的信息（是否目录、大小、修改时间、已知哈希、MIME）。不存在或你看不到时返回 not_found。",
			en:     "Show one file or directory (is_dir, size, mod time, known hashes, MIME). Returns not_found when it does not exist or is not visible to you.",
			schema: obj(props{"path": pPath("文件或目录")}, "path"),
			run:    statTool,
		},
		{
			name: "tree", title: "目录树", readOnly: true,
			zh: "递归列出目录下的条目（扁平列表、广度优先），depth 控制层数（默认 3，最多 40），分页返回。大目录请优先用 find 加条件。",
			en: "Recursively list entries under a directory (flat, breadth-first). depth limits the levels (default 3, max 40); paginated. Prefer find with conditions for big trees.",
			schema: obj(props{
				"path":   pPath("目录"),
				"depth":  integer(d("递归层数（默认 3，最多 40）", "levels (default 3, max 40)"), 1, 40),
				"limit":  pLimit(1000, 5000),
				"cursor": pCursor,
			}, "path"),
			run: treeTool,
		},
		{
			name: "find", title: "查找文件", readOnly: true,
			zh: "在目录下递归查找：名字通配（name，如 *.zip，不区分大小写）或正则（regex，RE2），类型、大小范围、修改时间范围；驱动支持时走服务端搜索。默认深度 10，分页返回。",
			en: "Search recursively under a directory by name glob (e.g. *.zip, case-insensitive) or RE2 regex, type, size range and modification time range; uses server-side search when the driver supports it. Default depth 10, paginated.",
			schema: obj(props{
				"path":            pPath("搜索范围（目录）"),
				"name":            str(d("名字通配（* ?）", "name glob (* ?)")),
				"regex":           str(d("名字正则（RE2）", "name regex (RE2)")),
				"type":            enum(d("只找文件或只找目录", "only files or only directories"), "file", "dir"),
				"min_size":        integer(d("最小字节数", "minimum size in bytes"), 0, 0),
				"max_size":        integer(d("最大字节数（0 不限）", "maximum size in bytes (0 = no limit)"), 0, 0),
				"modified_after":  str(d("修改时间晚于（RFC 3339）", "modified after (RFC 3339)")),
				"modified_before": str(d("修改时间早于（RFC 3339）", "modified before (RFC 3339)")),
				"max_depth":       integer(d("最大递归深度（默认 10）", "maximum depth (default 10)"), 1, 40),
				"limit":           pLimit(100, 1000),
				"cursor":          pCursor,
			}, "path"),
			run: findTool,
		},
		{
			name: "read_file", title: "读文件", readOnly: true,
			zh: "读取文件内容，单次最多 10 MiB。三种方式：整文件（大文件自动截断，返回 next_offset 继续读）；字节区间（offset + length）；按行（start_line 从 1 开始 + line_count）。" +
				"encoding=auto（默认）时 UTF-8 文本原样返回、二进制返回 base64；text 强制文本（非法字节替换）；base64 强制 base64。" +
				"读到整个文件时返回 sha256，可作为 write_file 的 if_match 防止覆盖别人的修改。",
			en: "Read file content, at most 10 MiB per call: whole file (truncated with next_offset when big), a byte range (offset + length), or lines (start_line from 1 + line_count). " +
				"encoding=auto (default) returns UTF-8 text as is and binary as base64; text forces text; base64 forces base64. " +
				"When the whole file was read, sha256 is returned; pass it as write_file's if_match to avoid overwriting concurrent changes.",
			schema: obj(props{
				"path":       pPath("文件"),
				"offset":     integer(d("起始字节（默认 0）", "start byte (default 0)"), 0, 0),
				"length":     integer(d("读取字节数（默认读到末尾，最多 10 MiB）", "bytes to read (default to the end, max 10 MiB)"), 1, MaxReadBytes),
				"start_line": integer(d("按行读取：起始行号（从 1 开始）", "line mode: first line number (1-based)"), 1, 0),
				"line_count": integer(d("按行读取：行数（默认读到 10 MiB 上限或文件末尾）", "line mode: number of lines (default until 10 MiB or EOF)"), 1, 0),
				"encoding":   enum(d("返回编码", "returned encoding"), "auto", "text", "base64"),
			}, "path"),
			run: readFile,
		},
		{
			name: "write_file", title: "写文件", write: true, destructive: true,
			zh: "创建或覆盖文件（父目录自动创建）。content 为文本（encoding=text，默认）或 base64（encoding=base64），解码后最多 10 MiB；更大的文件请用 upload_from_host 或 upload_from_url。" +
				"默认目标已存在时报错（conflict=error）；覆盖必须显式 conflict=overwrite。if_absent=true 要求原文件不存在；if_match 给出 sha256 时，原文件内容必须与之一致（防并发覆盖）。",
			en: "Create or overwrite a file (parent directories are created). content is text (encoding=text, default) or base64, at most 10 MiB decoded; use upload_from_host / upload_from_url for bigger files. " +
				"By default an existing target is an error; pass conflict=overwrite explicitly. if_absent=true requires the file not to exist; if_match (sha256) requires the current content to match.",
			schema: obj(props{
				"path":      pPath("文件"),
				"content":   str(d("文件内容", "file content")),
				"encoding":  enum(d("content 的编码", "encoding of content"), "text", "base64"),
				"conflict":  pConflict,
				"if_absent": boolean(d("要求目标不存在", "require that the target does not exist")),
				"if_match":  str(d("要求目标当前内容的 sha256 等于它（小写十六进制）", "require the target's current sha256 (lowercase hex) to equal this")),
				"mod_time":  str(d("希望设置的修改时间（RFC 3339，存储支持时）", "desired modification time (RFC 3339, when supported)")),
			}, "path", "content"),
			run: writeFile,
		},
		{
			name: "edit_file", title: "编辑文件", write: true, destructive: true,
			zh: "对文本文件做精确替换：把 old_text 换成 new_text。old_text 必须在文件里恰好出现一次（多处匹配或找不到都报错，请带上足够的上下文使之唯一），replace_all=true 时替换全部。返回替换次数。",
			en: "Exact text replacement in a text file: replace old_text with new_text. old_text must occur exactly once (include enough context), unless replace_all=true replaces every occurrence. Returns the count.",
			schema: obj(props{
				"path":        pPath("文件"),
				"old_text":    str(d("要替换的原文（逐字匹配，含空白与换行）", "text to replace (exact, including whitespace and newlines)")),
				"new_text":    str(d("替换后的文本（可以为空表示删除）", "replacement text (may be empty to delete)")),
				"replace_all": boolean(d("替换全部出现", "replace every occurrence")),
			}, "path", "old_text", "new_text"),
			run: editFile,
		},
		{
			name: "append_file", title: "追加文件", write: true,
			zh: "在文件末尾追加内容（文件不存在时创建）。content 为文本或 base64，最多 10 MiB。适合写日志、追加记录。",
			en: "Append content to the end of a file (created when missing). content is text or base64, at most 10 MiB. Good for logs and records.",
			schema: obj(props{
				"path":     pPath("文件"),
				"content":  str(d("追加的内容", "content to append")),
				"encoding": enum(d("content 的编码", "encoding of content"), "text", "base64"),
			}, "path", "content"),
			run: appendFile,
		},
		{
			name: "mkdir", title: "新建目录", write: true, idempotent: true,
			zh:     "创建目录（含缺失的父目录）；已存在的目录视为成功。",
			en:     "Create a directory (and missing parents); an existing directory counts as success.",
			schema: obj(props{"path": pPath("目录")}, "path"),
			run:    mkdirTool,
		},
		{
			name: "rename", title: "改名", write: true,
			zh:     "在原目录内改名（只改最后一段名字）。要移到别的目录用 move。",
			en:     "Rename within the same directory (last segment only). Use move to change directories.",
			schema: obj(props{"path": pPath("文件或目录"), "new_name": str(d("新名字（不含 /）", "new name (no /)"))}, "path", "new_name"),
			run:    renameTool,
		},
		{
			name: "move", title: "移动", write: true, destructive: true,
			zh: "移动文件或目录到 dst（dst 是目标的完整路径，不是目标目录）。同存储且驱动支持时立即完成并返回 entry；跨存储或大目录转为传输任务并返回 task（复制成功后才删源）。",
			en: "Move a file or directory to dst (the full target path, not the parent directory). Same-storage moves supported by the driver finish immediately and return entry; others become a transfer task (source deleted only after a successful copy).",
			schema: obj(props{
				"src": pPath("源"), "dst": pPath("目标（完整路径）"), "conflict": pConflict, "wait_seconds": pWait,
			}, "src", "dst"),
			run: func(c *call, a json.RawMessage) (*result, error) { return moveCopy(c, a, true) },
		},
		{
			name: "copy", title: "复制", write: true,
			zh: "复制文件或目录到 dst（目标完整路径）。小文件与服务端复制立即完成并返回 entry；目录、大于 64 MiB 的文件、跨存储复制转为传输任务并返回 task。",
			en: "Copy a file or directory to dst (full target path). Small files and server-side copies finish immediately (entry); directories, files over 64 MiB and cross-storage copies become a transfer task.",
			schema: obj(props{
				"src": pPath("源"), "dst": pPath("目标（完整路径）"), "conflict": pConflict, "wait_seconds": pWait,
			}, "src", "dst"),
			run: func(c *call, a json.RawMessage) (*result, error) { return moveCopy(c, a, false) },
		},
		{
			name: "delete", title: "删除", write: true, destructive: true,
			zh: "删除文件或目录（目录递归）。默认进回收站（list_trash 可见、restore_trash 可恢复）。permanent=true 永久删除，需要令牌带 purge 权限。执行前请向用户确认。",
			en: "Delete a file or directory (recursively). Goes to the trash by default (see list_trash, restore_trash). permanent=true deletes for good and requires the purge permission. Confirm with the user first.",
			schema: obj(props{
				"path":      pPath("文件或目录"),
				"permanent": boolean(d("永久删除（需要 purge 权限）", "delete permanently (requires purge)")),
			}, "path"),
			run: deleteTool,
		},
		{
			name: "hash_file", title: "计算哈希", readOnly: true,
			zh:     "计算文件哈希（md5 / sha1 / sha256，默认 sha256）。驱动或存储已知时直接返回，否则读取整个文件计算。",
			en:     "Compute a file hash (md5 / sha1 / sha256, default sha256). Uses the driver's or stored value when known, otherwise reads the whole file.",
			schema: obj(props{"path": pPath("文件"), "algo": enum(d("算法", "algorithm"), "md5", "sha1", "sha256")}, "path"),
			run:    hashTool,
		},
		{
			name: "get_download_link", title: "获取下载直链", write: true,
			zh: "生成文件的直链 / 预签名下载地址（对象存储、网盘等驱动支持时），默认 15 分钟有效，最长 7 天。返回 url、下载时必须带的请求头 header 与过期时间。地址等同于文件的临时访问权，请只交给用户本人。",
			en: "Create a direct / presigned download URL (when the driver supports it), valid 15 minutes by default, at most 7 days. Returns url, required request headers and expiry. The URL grants temporary access; give it only to the user.",
			schema: obj(props{
				"path":            pPath("文件"),
				"expires_seconds": integer(d("有效期秒数（60–604800，默认 900）", "lifetime in seconds (60-604800, default 900)"), 60, 604800),
				"download":        boolean(d("加附件下载头（浏览器直接下载而不是打开）", "add an attachment header (download instead of open)")),
				"filename":        str(d("附件文件名（默认原名）", "attachment filename (default: original name)")),
			}, "path"),
			run: linkTool,
		},
		{
			name: "create_share_link", title: "创建分享", write: true,
			zh: "用存储自身的分享功能（百度网盘、阿里云盘等）创建分享链接。paths 必须在同一个存储里；expires_days 为 0 表示永久（驱动支持时）；password 为提取码（驱动要求的格式，如 4 位字母数字）。",
			en: "Create a share link with the storage's native sharing (Baidu, Aliyun Drive...). paths must be in the same storage; expires_days 0 = permanent (when supported); password is the extraction code in the driver's format (e.g. 4 alphanumerics).",
			schema: obj(props{
				"paths":        map[string]any{"type": "array", "description": d("要分享的路径（同一存储内）", "paths to share (same storage)"), "items": map[string]any{"type": "string"}, "minItems": 1},
				"expires_days": integer(d("有效天数（0 为永久）", "days valid (0 = permanent)"), 0, 3650),
				"password":     str(d("提取码", "extraction code")),
			}, "paths"),
			run: createShare,
		},
		{
			name: "list_shares", title: "列出分享", readOnly: true,
			zh:     "列出某个存储上的原生分享（只列出你能读取的路径的分享）。",
			en:     "List native shares of a storage (only shares of paths you can read).",
			schema: obj(props{"storage": str(d("存储名", "storage name"))}, "storage"),
			run:    listShares,
		},
		{
			name: "cancel_share", title: "取消分享", write: true, destructive: true,
			zh:     "取消某个存储上的一个原生分享（id 来自 list_shares）。",
			en:     "Cancel a native share of a storage (id from list_shares).",
			schema: obj(props{"storage": str(d("存储名", "storage name")), "id": str(d("分享 ID", "share ID"))}, "storage", "id"),
			run:    cancelShare,
		},
	}
}

// ---------- 列目录 ----------

func listDir(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path    string `json:"path"`
		Limit   int    `json:"limit"`
		Cursor  string `json:"cursor"`
		Sort    string `json:"sort"`
		Order   string `json:"order"`
		Name    string `json:"name"`
		Type    string `json:"type"`
		Refresh bool   `json:"refresh"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	limit := clampLimit(in.Limit, 200, 1000)
	if in.Name != "" {
		if _, err := path.Match(strings.ToLower(in.Name), ""); err != nil {
			return nil, apierr.BadRequest("name 不是合法的通配")
		}
	}
	if in.Sort == "" && in.Name == "" && in.Type == "" && in.Order == "" {
		// 直接用驱动分页
		cur := ""
		if in.Cursor != "" {
			if !strings.HasPrefix(in.Cursor, "d:") {
				return nil, apierr.BadRequest("cursor 不正确（换了排序或过滤条件后请从第一页开始）")
			}
			cur = in.Cursor[2:]
		}
		res, err := c.cfg.Engine.List(c.ctx, c.p, in.Path, vfs.ListOptions{Cursor: cur, Limit: limit, Refresh: in.Refresh})
		if err != nil {
			return nil, err
		}
		next := ""
		if res.NextCursor != "" {
			next = "d:" + res.NextCursor
		}
		return ok(map[string]any{"path": in.Path, "items": nonNil(res.Items), "next_cursor": next})
	}
	off, err := offsetCursor(in.Cursor, "o:")
	if err != nil {
		return nil, err
	}
	var all []engine.Entry
	cur := ""
	for {
		res, err := c.cfg.Engine.List(c.ctx, c.p, in.Path, vfs.ListOptions{Cursor: cur, Limit: 1000, Refresh: in.Refresh && cur == ""})
		if err != nil {
			return nil, err
		}
		for _, e := range res.Items {
			if in.Type == "file" && e.IsDir || in.Type == "dir" && !e.IsDir {
				continue
			}
			if in.Name != "" {
				if m, _ := path.Match(strings.ToLower(in.Name), strings.ToLower(e.Name)); !m {
					continue
				}
			}
			all = append(all, e)
		}
		if res.NextCursor == "" || res.NextCursor == cur {
			break
		}
		if len(all) >= maxListAll {
			return nil, apierr.New(apierr.CodeTooLarge, "目录条目超过 10 万，请不带排序与过滤分页列出，或用 find 加条件")
		}
		cur = res.NextCursor
	}
	sortEntries(all, in.Sort, in.Order == "desc")
	items, next := pageSlice(all, off, limit, "o:")
	return ok(map[string]any{"path": in.Path, "items": nonNil(items), "next_cursor": next, "total": len(all)})
}

func sortEntries(es []engine.Entry, key string, desc bool) {
	less := func(a, b engine.Entry) bool {
		switch key {
		case "size":
			if a.Size != b.Size {
				return a.Size < b.Size
			}
		case "mod_time":
			if !a.ModTime.Equal(b.ModTime) {
				return a.ModTime.Before(b.ModTime)
			}
		case "type":
			if a.IsDir != b.IsDir {
				return a.IsDir
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	}
	if key == "" {
		return
	}
	sort.SliceStable(es, func(i, j int) bool {
		if desc {
			return less(es[j], es[i])
		}
		return less(es[i], es[j])
	})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func clampLimit(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func offsetCursor(cur, prefix string) (int, error) {
	if cur == "" {
		return 0, nil
	}
	if !strings.HasPrefix(cur, prefix) {
		return 0, apierr.BadRequest("cursor 不正确（换了排序或过滤条件后请从第一页开始）")
	}
	n, err := strconv.Atoi(cur[len(prefix):])
	if err != nil || n < 0 {
		return 0, apierr.BadRequest("cursor 不正确")
	}
	return n, nil
}

func pageSlice[T any](all []T, off, limit int, prefix string) ([]T, string) {
	if off >= len(all) {
		return []T{}, ""
	}
	end := off + limit
	next := ""
	if end < len(all) {
		next = prefix + strconv.Itoa(end)
	} else {
		end = len(all)
	}
	return all[off:end], next
}

func statTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	e, err := c.cfg.Engine.Stat(c.ctx, c.p, in.Path)
	if err != nil {
		return nil, err
	}
	return ok(e)
}

func treeTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path   string `json:"path"`
		Depth  int    `json:"depth"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	depth := in.Depth
	if depth <= 0 {
		depth = 3
	}
	if depth > 40 {
		depth = 40
	}
	limit := clampLimit(in.Limit, 1000, 5000)
	off, err := offsetCursor(in.Cursor, "t:")
	if err != nil {
		return nil, err
	}
	if off+limit+1 > engine.MaxTreeEntries {
		return nil, apierr.New(apierr.CodeTooLarge, "目录树超过 10 万项，请缩小范围或用 find")
	}
	all, err := c.cfg.Engine.Tree(c.ctx, c.p, in.Path, depth, off+limit+1)
	if err != nil {
		return nil, err
	}
	items, next := pageSlice(all, off, limit, "t:")
	return ok(map[string]any{"path": in.Path, "depth": depth, "items": nonNil(items), "next_cursor": next})
}

func parseTime(name, s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, apierr.BadRequest("%s 必须是 RFC 3339 时间，如 2026-12-04T10:00:00+08:00", name)
	}
	return &t, nil
}

func findTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path           string `json:"path"`
		Name           string `json:"name"`
		Regex          string `json:"regex"`
		Type           string `json:"type"`
		MinSize        int64  `json:"min_size"`
		MaxSize        int64  `json:"max_size"`
		ModifiedAfter  string `json:"modified_after"`
		ModifiedBefore string `json:"modified_before"`
		MaxDepth       int    `json:"max_depth"`
		Limit          int    `json:"limit"`
		Cursor         string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	after, err := parseTime("modified_after", in.ModifiedAfter)
	if err != nil {
		return nil, err
	}
	before, err := parseTime("modified_before", in.ModifiedBefore)
	if err != nil {
		return nil, err
	}
	res, err := c.cfg.Engine.Find(c.ctx, c.p, engine.FindQuery{Path: in.Path, Name: in.Name, Regex: in.Regex, Type: in.Type,
		MinSize: in.MinSize, MaxSize: in.MaxSize, ModifiedAfter: after, ModifiedBefore: before, MaxDepth: in.MaxDepth,
		Limit: clampLimit(in.Limit, 100, 1000), Cursor: in.Cursor})
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"path": in.Path, "items": nonNil(res.Items), "next_cursor": res.NextCursor})
}

// ---------- 读写 ----------

func readFile(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path      string `json:"path"`
		Offset    int64  `json:"offset"`
		Length    int64  `json:"length"`
		StartLine int64  `json:"start_line"`
		LineCount int64  `json:"line_count"`
		Encoding  string `json:"encoding"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	switch in.Encoding {
	case "", "auto", "text", "base64":
	default:
		return nil, apierr.BadRequest("encoding 只能是 auto、text 或 base64")
	}
	if in.Offset < 0 || in.Length < 0 || in.StartLine < 0 || in.LineCount < 0 {
		return nil, apierr.BadRequest("offset、length、start_line、line_count 不能为负数")
	}
	lineMode := in.StartLine > 0 || in.LineCount > 0
	if lineMode && (in.Offset > 0 || in.Length > 0) {
		return nil, apierr.BadRequest("按行读取（start_line / line_count）与字节区间（offset / length）不能同时使用")
	}
	if lineMode {
		return readLines(c, in.Path, in.StartLine, in.LineCount, in.Encoding)
	}
	length := in.Length
	if length == 0 || length > MaxReadBytes {
		length = MaxReadBytes
	}
	// 多读一个字节判断是否到达末尾
	rc, ent, err := c.cfg.Engine.Open(c.ctx, c.p, in.Path, vfs.ReadOptions{Offset: in.Offset, Length: length + 1})
	if err != nil {
		if errors.Is(err, vfs.ErrInvalidPath) || errors.Is(err, vfs.ErrNotExist) || errors.Is(err, vfs.ErrIsDir) {
			return nil, err
		}
		// 部分驱动对超出末尾的区间报错：起点在文件末尾时按空内容返回
		if ent2, serr := c.cfg.Engine.Stat(c.ctx, c.p, in.Path); serr == nil && !ent2.IsDir && ent2.Size >= 0 && in.Offset >= ent2.Size {
			return ok(readResult(ent2, in.Offset, nil, true, in.Encoding, in.Offset == 0))
		}
		return nil, err
	}
	defer rc.Close()
	buf, err := io.ReadAll(io.LimitReader(rc, length+1))
	if err != nil {
		return nil, err
	}
	eof := int64(len(buf)) <= length
	if !eof {
		buf = buf[:length]
	}
	if in.Length > 0 && int64(len(buf)) == in.Length && ent.Size >= 0 && in.Offset+in.Length >= ent.Size {
		eof = true
	}
	return ok(readResult(ent, in.Offset, buf, eof, in.Encoding, in.Offset == 0))
}

// readResult 组装 read_file 的返回。
func readResult(ent engine.Entry, off int64, buf []byte, eof bool, encoding string, fromStart bool) map[string]any {
	out := map[string]any{"path": ent.Path, "size": ent.Size, "mod_time": ent.ModTime, "offset": off}
	if fromStart && eof {
		sum := sha256.Sum256(buf)
		out["sha256"] = hex.EncodeToString(sum[:])
	}
	content, enc, used := encodeContent(buf, encoding, eof)
	out["content"] = content
	out["encoding"] = enc
	out["bytes"] = used
	out["eof"] = eof && used == len(buf)
	if !(eof && used == len(buf)) {
		out["next_offset"] = off + int64(used)
		out["truncated"] = true
	}
	return out
}

// encodeContent 按要求编码内容，返回内容、实际编码与实际编入的字节数（auto 文本模式会去掉末尾被截断的半个字符）。
func encodeContent(buf []byte, encoding string, eof bool) (string, string, int) {
	switch encoding {
	case "base64":
		return base64.StdEncoding.EncodeToString(buf), "base64", len(buf)
	case "text":
		return strings.ToValidUTF8(string(buf), "�"), "text", len(buf)
	}
	n := len(buf)
	if !eof {
		// 区间末尾可能切在一个多字节字符中间：退回到字符边界
		for i := 0; i < utf8.UTFMax && n > 0; i++ {
			if utf8.Valid(buf[:n]) {
				break
			}
			n--
		}
		if n == 0 || !utf8.Valid(buf[:n]) {
			n = len(buf)
		}
	}
	if isText(buf[:n]) {
		return string(buf[:n]), "text", n
	}
	return base64.StdEncoding.EncodeToString(buf), "base64", len(buf)
}

func isText(b []byte) bool {
	return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0
}

func readLines(c *call, p string, start, count int64, encoding string) (*result, error) {
	if start <= 0 {
		start = 1
	}
	rc, ent, err := c.cfg.Engine.Open(c.ctx, c.p, p, vfs.ReadOptions{Length: -1})
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	br := bufio.NewReaderSize(rc, 64<<10)
	var (
		line    int64 = 1
		scanned int64
		out     bytes.Buffer
		got     int64
		startAt int64 = -1
		eof     bool
		trunc   bool
	)
	for {
		if scanned > maxLineScan {
			return nil, apierr.New(apierr.CodeTooLarge, "按行读取最多扫描 512 MiB，请改用 offset + length 按字节读取")
		}
		chunk, err := br.ReadSlice('\n')
		full := err == nil
		if len(chunk) > 0 {
			if line >= start && (count == 0 || got < count) {
				if startAt < 0 {
					startAt = scanned
				}
				if out.Len()+len(chunk) > MaxReadBytes {
					trunc = true
					break
				}
				out.Write(chunk)
			}
			scanned += int64(len(chunk))
		}
		if err != nil && err != bufio.ErrBufferFull {
			if err == io.EOF {
				eof = true
				if len(chunk) > 0 && line >= start {
					got++
				}
				break
			}
			return nil, err
		}
		if full {
			if line >= start {
				got++
			}
			line++
			if count > 0 && got >= count {
				break
			}
		}
	}
	if startAt < 0 {
		startAt = scanned
	}
	buf := out.Bytes()
	res := map[string]any{"path": ent.Path, "size": ent.Size, "mod_time": ent.ModTime, "start_line": start, "lines": got, "offset": startAt}
	content, enc, _ := encodeContent(buf, encoding, true)
	res["content"], res["encoding"] = content, enc
	if trunc {
		res["truncated"] = true
		res["next_line"] = start + got
	} else if !eof {
		res["next_line"] = start + got
	} else {
		res["eof"] = true
	}
	return ok(res)
}

// decodeContent 把 text / base64 内容解码成字节，限制 10 MiB。
func decodeContent(content, encoding string) ([]byte, error) {
	var b []byte
	switch encoding {
	case "", "text":
		b = []byte(content)
	case "base64":
		var err error
		if b, err = decodeB64(content); err != nil {
			return nil, apierr.BadRequest("content 不是合法的 base64")
		}
	default:
		return nil, apierr.BadRequest("encoding 只能是 text 或 base64")
	}
	if len(b) > MaxReadBytes {
		return nil, apierr.New(apierr.CodeTooLarge, "单次最多写入 10 MiB；更大的文件请用 upload_from_host 或 upload_from_url")
	}
	return b, nil
}

func decodeB64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

func parseConflict(s string, def engine.Conflict) (engine.Conflict, error) {
	switch engine.Conflict(s) {
	case "":
		return def, nil
	case engine.ConflictError, engine.ConflictOverwrite, engine.ConflictSkip, engine.ConflictRename:
		return engine.Conflict(s), nil
	}
	return "", apierr.BadRequest("conflict 只能是 error、overwrite、skip 或 rename")
}

func writeFile(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path     string `json:"path"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		Conflict string `json:"conflict"`
		IfAbsent bool   `json:"if_absent"`
		IfMatch  string `json:"if_match"`
		ModTime  string `json:"mod_time"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	data, err := decodeContent(in.Content, in.Encoding)
	if err != nil {
		return nil, err
	}
	cf, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		return nil, err
	}
	if in.IfMatch != "" {
		in.IfMatch = strings.ToLower(strings.TrimSpace(in.IfMatch))
		if len(in.IfMatch) != 64 {
			return nil, apierr.BadRequest("if_match 必须是 64 位十六进制 sha256")
		}
		if cf == engine.ConflictError {
			// 给了 if_match 就表示要覆盖这个确定的版本
			cf = engine.ConflictOverwrite
		}
	}
	mt, err := parseTime("mod_time", in.ModTime)
	if err != nil {
		return nil, err
	}
	opt := engine.WriteOptions{Size: int64(len(data)), Conflict: cf, IfMatch: in.IfMatch, IfAbsent: in.IfAbsent}
	if mt != nil {
		opt.ModTime = *mt
	}
	ent, err := c.cfg.Engine.Write(c.ctx, c.p, in.Path, bytes.NewReader(data), opt)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return ok(map[string]any{"entry": ent, "bytes": len(data), "sha256": hex.EncodeToString(sum[:])})
}

func editFile(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path       string  `json:"path"`
		OldText    *string `json:"old_text"`
		NewText    *string `json:"new_text"`
		ReplaceAll bool    `json:"replace_all"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.OldText == nil || *in.OldText == "" {
		return nil, apierr.BadRequest("old_text 不能为空")
	}
	if in.NewText == nil {
		return nil, apierr.BadRequest("缺少 new_text（删除时传空字符串）")
	}
	if *in.OldText == *in.NewText {
		return nil, apierr.BadRequest("old_text 与 new_text 相同，没有需要修改的内容")
	}
	n, ent, err := c.cfg.Engine.Edit(c.ctx, c.p, in.Path, *in.OldText, *in.NewText, in.ReplaceAll)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"entry": ent, "replacements": n})
}

func appendFile(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path     string `json:"path"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	data, err := decodeContent(in.Content, in.Encoding)
	if err != nil {
		return nil, err
	}
	ent, err := c.cfg.Engine.Append(c.ctx, c.p, in.Path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"entry": ent, "appended": len(data)})
}

func mkdirTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	ent, err := c.cfg.Engine.Mkdir(c.ctx, c.p, in.Path)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"entry": ent})
}

func renameTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if err := vfs.ValidName(in.NewName); err != nil {
		return nil, err
	}
	ent, err := c.cfg.Engine.Rename(c.ctx, c.p, in.Path, in.NewName)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"entry": ent})
}

func moveCopy(c *call, args json.RawMessage, move bool) (*result, error) {
	var in struct {
		Src         string `json:"src"`
		Dst         string `json:"dst"`
		Conflict    string `json:"conflict"`
		WaitSeconds int    `json:"wait_seconds"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	cf, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		return nil, err
	}
	var ent *engine.Entry
	var task *engine.Task
	if move {
		ent, task, err = c.cfg.Engine.Move(c.ctx, c.p, in.Src, in.Dst, cf)
	} else {
		ent, task, err = c.cfg.Engine.Copy(c.ctx, c.p, in.Src, in.Dst, cf)
	}
	if err != nil {
		return nil, err
	}
	if task != nil {
		t, err := c.maybeWait(*task, in.WaitSeconds)
		if err != nil {
			return nil, err
		}
		return ok(map[string]any{"task": t, "async": true})
	}
	return ok(map[string]any{"entry": ent, "async": false})
}

func deleteTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path      string `json:"path"`
		Permanent bool   `json:"permanent"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Permanent && !c.p.Token.Purge {
		return nil, apierr.New(apierr.CodePermission, "令牌没有 purge 权限，不能永久删除；去掉 permanent 可删除进回收站")
	}
	if err := c.cfg.Engine.Delete(c.ctx, c.p, in.Path, in.Permanent); err != nil {
		return nil, err
	}
	return ok(map[string]any{"deleted": in.Path, "permanent": in.Permanent})
}

func hashTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path string `json:"path"`
		Algo string `json:"algo"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Algo == "" {
		in.Algo = vfs.HashSHA256
	}
	switch in.Algo {
	case vfs.HashMD5, vfs.HashSHA1, vfs.HashSHA256:
	default:
		return nil, apierr.BadRequest("algo 只能是 md5、sha1 或 sha256")
	}
	h, err := c.cfg.Engine.Hash(c.ctx, c.p, in.Path, in.Algo)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"path": in.Path, "algo": in.Algo, "hash": h})
}

func linkTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path           string `json:"path"`
		ExpiresSeconds int64  `json:"expires_seconds"`
		Download       bool   `json:"download"`
		Filename       string `json:"filename"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	exp := time.Duration(in.ExpiresSeconds) * time.Second
	if in.ExpiresSeconds == 0 {
		exp = engine.DefaultLinkExpiry
	}
	if exp < time.Minute || exp > engine.MaxLinkExpiry {
		return nil, apierr.BadRequest("expires_seconds 必须在 60 到 604800 之间")
	}
	if in.Filename != "" {
		if err := vfs.ValidName(in.Filename); err != nil {
			return nil, err
		}
	}
	lk, err := c.cfg.Engine.Link(c.ctx, c.p, in.Path, vfs.LinkOptions{Expires: exp, Download: in.Download, Filename: in.Filename})
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"path": in.Path, "link": lk})
}

func createShare(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Paths       []string `json:"paths"`
		ExpiresDays int      `json:"expires_days"`
		Password    string   `json:"password"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if len(in.Paths) == 0 {
		return nil, apierr.BadRequest("paths 不能为空")
	}
	if in.ExpiresDays < 0 || in.ExpiresDays > 3650 {
		return nil, apierr.BadRequest("expires_days 必须在 0 到 3650 之间")
	}
	sh, err := c.cfg.Engine.CreateShare(c.ctx, c.p, in.Paths, vfs.ShareOptions{Expires: time.Duration(in.ExpiresDays) * 24 * time.Hour, Password: in.Password})
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"share": sh})
}

func listShares(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Storage string `json:"storage"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	list, err := c.cfg.Engine.ListShares(c.ctx, c.p, strings.Trim(in.Storage, "/"))
	if err != nil {
		return nil, err
	}
	return ok(newPage(list, ""))
}

func cancelShare(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Storage string `json:"storage"`
		ID      string `json:"id"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, apierr.BadRequest("缺少 id")
	}
	if err := c.cfg.Engine.CancelShare(c.ctx, c.p, strings.Trim(in.Storage, "/"), in.ID); err != nil {
		return nil, err
	}
	return ok(map[string]any{"canceled": in.ID})
}
