// Package audit 记录与检索审计（spec §12.6）：登录、账号与授权变更、存储增删改、文件的写入 / 删除 / 移动 / 复制 / 下载 / 分享、
// 打开与转存别人的分享链接、
// 挂载、Web 端开关、升级。来源区分本机 / Web / 客户端 / MCP / 定时任务，记录账号或令牌、路径、大小、结果。
// 保留 365 天，可检索并导出 CSV（防公式注入）。
//
// 写入是同步的（SQLite 单行插入很快），这样写类 MCP 工具可以在返回里带审计 ID（spec §13.2）。
// 审计里不出现任何凭据：路径与错误信息写入前经过 Redact 去掉签名地址的查询参数与疑似令牌。
package audit

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// Retention 是审计保留期。
const Retention = 365 * 24 * time.Hour

// 常用动作名（按「对象.动作」命名，检索时按前缀匹配）。
const (
	ActLogin          = "auth.login"
	ActLoginFailed    = "auth.login_failed"
	ActLogout         = "auth.logout"
	ActLocked         = "auth.locked"
	ActTOTPBind       = "auth.totp_bind"
	ActTOTPReset      = "auth.totp_reset"
	ActPasswordChange = "auth.password_change"
	ActReauth         = "auth.reauth"
	ActSessionRevoke  = "auth.session_revoke"
	ActDeviceCreate   = "auth.device_create"
	ActDeviceRevoke   = "auth.device_revoke"
	ActUserAdd        = "user.add"
	ActUserEdit       = "user.edit"
	ActUserRemove     = "user.remove"
	ActUserUnlock     = "user.unlock"
	ActGrantChange    = "user.grant"
	ActTokenCreate    = "token.create"
	ActTokenRevoke    = "token.revoke"
	ActStorageAdd     = "storage.add"
	ActStorageEdit    = "storage.edit"
	ActStorageRemove  = "storage.remove"
	ActStorageLogin   = "storage.login"
	ActFSWrite        = "fs.write"
	ActFSEdit         = "fs.edit"
	ActFSAppend       = "fs.append"
	ActFSMkdir        = "fs.mkdir"
	ActFSRename       = "fs.rename"
	ActFSMove         = "fs.move"
	ActFSCopy         = "fs.copy"
	ActFSDelete       = "fs.delete"
	ActFSPurge        = "fs.purge"
	ActFSRestore      = "fs.restore"
	ActFSDownload     = "fs.download"
	ActFSLink         = "fs.link"
	ActFSShare        = "fs.share"
	ActFSShareCancel  = "fs.share_cancel"
	// 访问链接（spec §8.5）：记路径、域名、是否签名、有效期，不记地址本身。
	ActLinkPublic       = "link.public"
	ActLinkPublicExport = "link.public_export"
	ActTaskCreate       = "task.create"
	ActShareInspect     = "share.inspect" // 打开别人的分享链接浏览（不记提取码）
	ActShareSave        = "share.save"    // 转存别人分享的文件（不记提取码）
	ActJobCreate        = "job.create"
	ActJobEdit          = "job.edit"
	ActJobRemove        = "job.remove"
	ActJobRun           = "job.run"
	ActMount            = "mount.add"
	ActUnmount          = "mount.remove"
	ActMountFree        = "mount.free"
	ActRemoteAdd        = "remote.add"
	ActRemoteRemove     = "remote.remove"
	ActServerOn         = "server.on"
	ActServerOff        = "server.off"
	ActServerSetup      = "server.setup"
	ActSettings         = "settings.change"
	ActUpdate           = "update.apply"
	ActHostRead         = "host.read"
	ActHostWrite        = "host.write"
)

// Entry 是一条审计记录。
type Entry struct {
	ID       int64          `json:"id"`
	At       time.Time      `json:"at"`
	UserID   int64          `json:"user_id"` // 0 = 本机所有者 / 系统
	Username string         `json:"username,omitempty"`
	TokenID  int64          `json:"token_id,omitempty"`
	Source   string         `json:"source"` // local / web / client / mcp / job / system
	Action   string         `json:"action"`
	Path     string         `json:"path,omitempty"`
	Path2    string         `json:"path2,omitempty"`
	Size     int64          `json:"size,omitempty"`
	OK       bool           `json:"ok"`
	Error    string         `json:"error,omitempty"`
	IP       string         `json:"ip,omitempty"`
	Detail   map[string]any `json:"detail,omitempty"`
}

// Log 是审计服务。
type Log struct {
	st  *store.Store
	now func() time.Time
}

// New 创建审计服务。
func New(st *store.Store) *Log { return &Log{st: st, now: st.Now} }

// Record 同步写入一条审计，返回审计 ID。
func (l *Log) Record(ctx context.Context, e Entry) (int64, error) {
	if e.Action == "" {
		return 0, errors.New("审计缺少动作")
	}
	if e.At.IsZero() {
		e.At = l.now()
	}
	e.Path = clip(Redact(e.Path), 4096)
	e.Path2 = clip(Redact(e.Path2), 4096)
	e.Error = clip(Redact(e.Error), 2000)
	e.Username = clip(e.Username, 128)
	e.IP = clip(e.IP, 64)
	detail := "{}"
	if len(e.Detail) > 0 {
		if b, err := json.Marshal(redactDetail(e.Detail)); err == nil {
			detail = clip(string(b), 16384)
			if !json.Valid([]byte(detail)) {
				detail = "{}"
			}
		}
	}
	// 写审计不应因调用方的请求被取消而丢失
	res, err := l.st.Exec(context.WithoutCancel(ctx), `INSERT INTO audit (at, user_id, username, token_id, source, action, path, path2, size, ok, error, ip, detail)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.At.UnixMilli(), e.UserID, e.Username, e.TokenID, e.Source, e.Action, e.Path, e.Path2,
		e.Size, e.OK, e.Error, e.IP, detail)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Query 是检索条件（spec §12.6）。
type Query struct {
	UserID   *int64 // 账号（0 = 本机所有者 / 系统）
	Username string // 用户名精确匹配（不区分大小写）
	TokenID  int64
	Source   string
	Action   string // 前缀匹配，如 "fs." 或 "auth.login"
	Path     string // 路径前缀匹配（path 或 path2）
	Text     string // 在路径、错误与详情里包含匹配
	IP       string
	OK       *bool
	Since    time.Time // 含
	Until    time.Time // 不含
	Before   int64     // 游标：ID 小于它
	Limit    int       // 默认 100，最大 1000
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (q Query) where() (string, []any) {
	var conds []string
	var args []any
	add := func(c string, a ...any) { conds = append(conds, c); args = append(args, a...) }
	if q.UserID != nil {
		add("user_id = ?", *q.UserID)
	}
	if q.Username != "" {
		add("username = ? COLLATE NOCASE", q.Username)
	}
	if q.TokenID > 0 {
		add("token_id = ?", q.TokenID)
	}
	if q.Source != "" {
		add("source = ?", q.Source)
	}
	if q.Action != "" {
		add(`action LIKE ? ESCAPE '\'`, escapeLike(q.Action)+"%")
	}
	if q.Path != "" {
		p := escapeLike(q.Path) + "%"
		add(`(path LIKE ? ESCAPE '\' OR path2 LIKE ? ESCAPE '\')`, p, p)
	}
	if q.Text != "" {
		p := "%" + escapeLike(q.Text) + "%"
		add(`(path LIKE ? ESCAPE '\' OR path2 LIKE ? ESCAPE '\' OR error LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`, p, p, p, p)
	}
	if q.IP != "" {
		add("ip = ?", q.IP)
	}
	if q.OK != nil {
		add("ok = ?", *q.OK)
	}
	if !q.Since.IsZero() {
		add("at >= ?", q.Since.UnixMilli())
	}
	if !q.Until.IsZero() {
		add("at < ?", q.Until.UnixMilli())
	}
	if q.Before > 0 {
		add("id < ?", q.Before)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func scanEntry(rows interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var at int64
	var detail string
	if err := rows.Scan(&e.ID, &at, &e.UserID, &e.Username, &e.TokenID, &e.Source, &e.Action, &e.Path, &e.Path2, &e.Size, &e.OK, &e.Error, &e.IP, &detail); err != nil {
		return e, err
	}
	e.At = time.UnixMilli(at)
	if detail != "" && detail != "{}" {
		_ = json.Unmarshal([]byte(detail), &e.Detail)
	}
	return e, nil
}

const cols = `id, at, user_id, username, token_id, source, action, path, path2, size, ok, error, ip, detail`

// List 检索审计记录（新的在前），返回一页与下一页游标（没有更多时为 0）。
func (l *Log) List(ctx context.Context, q Query) ([]Entry, int64, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	w, args := q.where()
	rows, err := l.st.R.QueryContext(ctx, `SELECT `+cols+` FROM audit`+w+` ORDER BY id DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var next int64
	if len(out) > limit {
		out = out[:limit]
		next = out[limit-1].ID
	}
	return out, next, nil
}

// Get 读一条审计。
func (l *Log) Get(ctx context.Context, id int64) (Entry, error) {
	e, err := scanEntry(l.st.R.QueryRowContext(ctx, `SELECT `+cols+` FROM audit WHERE id = ?`, id))
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return e, store.ErrNotFound
		}
		return e, err
	}
	return e, nil
}

// ExportCSV 按条件导出 CSV（不分页，最多 maxRows 行，0 表示 100 万）。单元格做防公式注入处理。
func (l *Log) ExportCSV(ctx context.Context, w io.Writer, q Query, maxRows int) error {
	if maxRows <= 0 {
		maxRows = 1_000_000
	}
	q.Before = 0
	wh, args := q.where()
	rows, err := l.st.R.QueryContext(ctx, `SELECT `+cols+` FROM audit`+wh+` ORDER BY id DESC LIMIT ?`, append(args, maxRows)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	// UTF-8 BOM：Excel 直接打开不乱码
	if _, err := io.WriteString(w, "\xef\xbb\xbf"); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"id", "time", "user_id", "username", "token_id", "source", "action", "path", "path2", "size", "ok", "error", "ip", "detail"}); err != nil {
		return err
	}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return err
		}
		detail := ""
		if len(e.Detail) > 0 {
			b, _ := json.Marshal(e.Detail)
			detail = string(b)
		}
		rec := []string{
			strconv.FormatInt(e.ID, 10), e.At.UTC().Format(time.RFC3339), strconv.FormatInt(e.UserID, 10), SafeCell(e.Username),
			strconv.FormatInt(e.TokenID, 10), SafeCell(e.Source), SafeCell(e.Action), SafeCell(e.Path), SafeCell(e.Path2),
			strconv.FormatInt(e.Size, 10), strconv.FormatBool(e.OK), SafeCell(e.Error), SafeCell(e.IP), SafeCell(detail),
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

// SafeCell 防 CSV 公式注入：以 = + - @ 制表符 回车 开头（含前导空白之后）的单元格前加单引号。
func SafeCell(s string) string {
	t := strings.TrimLeft(s, "  ")
	if t == "" {
		return s
	}
	switch t[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n', '|', '%':
		return "'" + s
	}
	// 全角等号、加号等在部分表格软件里也会被当成公式
	r, _ := utf8.DecodeRuneInString(t)
	switch r {
	case '＝', '＋', '－', '＠':
		return "'" + s
	}
	return s
}

// Prune 删除超过保留期（365 天）的记录，返回删除条数。
func (l *Log) Prune(ctx context.Context) (int64, error) {
	cut := l.now().Add(-Retention).UnixMilli()
	res, err := l.st.Exec(ctx, `DELETE FROM audit WHERE at < ?`, cut)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RunPrune 每天清理一次过期审计，直到 ctx 结束。
func (l *Log) RunPrune(ctx context.Context) {
	t := time.NewTimer(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_, _ = l.Prune(ctx)
		t.Reset(24 * time.Hour)
	}
}

// ---------- 去敏 ----------

// sensitiveParam 判断 URL 查询参数名是否可能携带签名或令牌。
func sensitiveParam(k string) bool {
	k = strings.ToLower(k)
	for _, s := range []string{"sign", "signature", "token", "key", "secret", "auth", "credential", "password", "passwd", "pwd",
		"session", "cookie", "x-amz-", "x-oss-", "x-cos-", "q-sign", "expires", "access", "ticket", "code"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

var (
	urlRe = regexp.MustCompile(`https?://[^\s"'<>]+`)
	// 常见令牌形态：本项目的 lmd_ / lmdv_ 令牌、Bearer 头、AWS 访问密钥 ID、长串十六进制 / base64
	tokenRes = []*regexp.Regexp{
		regexp.MustCompile(`lmdv?_[A-Za-z0-9_-]{16,}`),
		regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]{8,}`),
		regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`),
		regexp.MustCompile(`(?i)(password|passwd|secret|token|cookie|authorization)\s*[=:]\s*[^\s&,;]+`),
	}
)

// Redact 去掉字符串里的凭据：URL 中可能是签名或令牌的查询参数与用户信息、本项目令牌、Bearer 令牌、AWS 访问密钥等。
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = urlRe.ReplaceAllStringFunc(s, redactURL)
	for i, re := range tokenRes {
		keepName := i == len(tokenRes)-1 // 「password=xxx」保留键名，只隐藏值
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if keepName {
				if j := strings.IndexAny(m, "=:"); j > 0 {
					return m[:j+1] + "[已隐藏]"
				}
			}
			return "[已隐藏]"
		})
	}
	return s
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "[地址已隐藏]"
	}
	if u.User != nil {
		u.User = nil
	}
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for k := range q {
			if sensitiveParam(k) {
				q.Set(k, "REDACTED")
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	u.Fragment = ""
	return u.String()
}

func redactDetail(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.Contains(lk, "token") && !strings.HasSuffix(lk, "_id") ||
			strings.Contains(lk, "cookie") || strings.Contains(lk, "credential") || lk == "key" || strings.HasSuffix(lk, "_key") {
			out[k] = "[已隐藏]"
			continue
		}
		switch x := v.(type) {
		case string:
			out[k] = Redact(x)
		case map[string]any:
			out[k] = redactDetail(x)
		default:
			out[k] = v
		}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[:len(s)-1]
	}
	return s
}
