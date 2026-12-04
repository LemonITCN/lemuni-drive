package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ---------- 账号 ----------

func (s *Server) hUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListUsers(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]*userView, 0, len(list))
	for _, u := range list {
		out = append(out, viewUser(u))
	}
	ok(w, items(out, ""))
}

func (s *Server) targetUser(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	id, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, apierr.NotFound("账号"))
		return nil, false
	}
	u, err := s.st.UserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = apierr.NotFound("账号")
		}
		s.fail(w, r, err)
		return nil, false
	}
	return u, true
}

func (s *Server) hUserGet(w http.ResponseWriter, r *http.Request) {
	u, found := s.targetUser(w, r)
	if !found {
		return
	}
	ok(w, viewUser(u))
}

func validDisplayName(n string) error {
	if utf8.RuneCountInString(n) > 64 || strings.ContainsFunc(n, isCtl) {
		return apierr.BadRequest("显示名不超过 64 个字符且不能有控制字符")
	}
	return nil
}

func (s *Server) hUserCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Username      string  `json:"username"`
		Password      string  `json:"password"`
		DisplayName   string  `json:"display_name"`
		IsAdmin       bool    `json:"is_admin"`
		CanAddStorage *bool   `json:"can_add_storage"`
		MustChange    bool    `json:"must_change_password"`
		Grants        []grant `json:"grants"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	name := strings.TrimSpace(in.DisplayName)
	if err := validDisplayName(name); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.au.CreateUser(ctx, in.Username, in.Password, in.IsAdmin)
	if err != nil {
		s.record(ctx, r, audit.Entry{Action: audit.ActUserAdd, OK: false, Error: apierr.From(err).Message, Detail: map[string]any{"username": clip(in.Username, 64)}})
		s.fail(w, r, err)
		return
	}
	patch := store.UserPatch{}
	if name != "" {
		patch.DisplayName = &name
	}
	if in.CanAddStorage != nil {
		patch.CanAddStorage = in.CanAddStorage
	}
	if patch.DisplayName != nil || patch.CanAddStorage != nil {
		if err := s.st.UpdateUser(ctx, u.ID, patch); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if in.MustChange {
		if h := u.PasswordHash; h != "" {
			_ = s.st.SetUserPassword(ctx, u.ID, h, true)
		}
	}
	if len(in.Grants) > 0 {
		gs, err := s.grantsToStore(ctx, in.Grants)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if err := s.st.ReplaceGrants(ctx, u.ID, gs); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActUserAdd, OK: true, Detail: map[string]any{"user_id": u.ID, "username": u.Username, "is_admin": in.IsAdmin}})
	fresh, err := s.st.UserByID(ctx, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewUser(fresh))
}

// otherActiveAdmins 统计除 id 以外仍可用的管理员数量（防止删光 / 停用光管理员）。
func (s *Server) otherActiveAdmins(ctx context.Context, id int64) (int, error) {
	list, err := s.st.ListUsers(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, u := range list {
		if u.ID != id && u.IsAdmin && !u.Disabled {
			n++
		}
	}
	return n, nil
}

type userPatchReq struct {
	DisplayName   *string `json:"display_name,omitempty"`
	IsAdmin       *bool   `json:"is_admin,omitempty"`
	Disabled      *bool   `json:"disabled,omitempty"`
	CanAddStorage *bool   `json:"can_add_storage,omitempty"`
	// 以下三项也可以用独立的接口（reset-password、reset-totp、unlock）。
	Password   string `json:"password,omitempty"`
	MustChange bool   `json:"must_change_password,omitempty"`
	ResetTOTP  bool   `json:"reset_totp,omitempty"`
	Unlock     bool   `json:"unlock,omitempty"`
}

func (s *Server) hUserUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, found := s.targetUser(w, r)
	if !found {
		return
	}
	var in userPatchReq
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	self := ident(r).user != nil && ident(r).user.ID == u.ID
	sensitive := in.IsAdmin != nil || in.Disabled != nil || in.Password != "" || in.ResetTOTP
	if sensitive {
		if err := s.requireReauth(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if (in.IsAdmin != nil && !*in.IsAdmin && u.IsAdmin) || (in.Disabled != nil && *in.Disabled && !u.Disabled) {
		if self {
			s.fail(w, r, apierr.Forbidden("不能取消自己的管理员身份或停用自己"))
			return
		}
		if u.IsAdmin {
			n, err := s.otherActiveAdmins(ctx, u.ID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if n == 0 {
				s.fail(w, r, apierr.Conflict("至少要保留一个可用的管理员"))
				return
			}
		}
	}
	if in.ResetTOTP && self {
		s.fail(w, r, apierr.Forbidden("不能重置自己的两步验证；请在「我的」里更换验证器"))
		return
	}
	if in.DisplayName != nil {
		n := strings.TrimSpace(*in.DisplayName)
		if err := validDisplayName(n); err != nil {
			s.fail(w, r, err)
			return
		}
		in.DisplayName = &n
	}
	if in.DisplayName != nil || in.IsAdmin != nil || in.Disabled != nil || in.CanAddStorage != nil {
		if err := s.st.UpdateUser(ctx, u.ID, store.UserPatch{DisplayName: in.DisplayName, IsAdmin: in.IsAdmin, Disabled: in.Disabled, CanAddStorage: in.CanAddStorage}); err != nil {
			s.fail(w, r, err)
			return
		}
		if (in.Disabled != nil && *in.Disabled) || (in.IsAdmin != nil && !*in.IsAdmin && u.IsAdmin) {
			// 停用或降权后立即吊销全部会话、设备令牌与 MCP 令牌
			if err := s.au.RevokeAll(ctx, u.ID); err != nil {
				s.fail(w, r, err)
				return
			}
		}
	}
	if in.Password != "" {
		if err := s.au.ResetPassword(ctx, u.ID, in.Password, in.MustChange); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if in.ResetTOTP {
		if err := s.au.ResetTOTP(ctx, u.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		s.record(ctx, r, audit.Entry{Action: audit.ActTOTPReset, OK: true, Detail: map[string]any{"user_id": u.ID, "username": u.Username}})
	}
	if in.Unlock {
		if err := s.au.Unlock(ctx, u.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		s.record(ctx, r, audit.Entry{Action: audit.ActUserUnlock, OK: true, Detail: map[string]any{"user_id": u.ID, "username": u.Username}})
	}
	detail := map[string]any{"user_id": u.ID, "username": u.Username}
	if in.IsAdmin != nil {
		detail["is_admin"] = *in.IsAdmin
	}
	if in.Disabled != nil {
		detail["disabled"] = *in.Disabled
	}
	if in.Password != "" {
		detail["password_reset"] = true
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActUserEdit, OK: true, Detail: detail})
	fresh, err := s.st.UserByID(ctx, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, viewUser(fresh))
}

func (s *Server) hUserDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, found := s.targetUser(w, r)
	if !found {
		return
	}
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	if id := ident(r); id.user != nil && id.user.ID == u.ID {
		s.fail(w, r, apierr.Forbidden("不能删除自己"))
		return
	}
	if u.IsAdmin && !u.Disabled {
		n, err := s.otherActiveAdmins(ctx, u.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if n == 0 {
			s.fail(w, r, apierr.Conflict("至少要保留一个可用的管理员"))
			return
		}
	}
	_ = s.au.RevokeAll(ctx, u.ID)
	if err := s.st.DeleteUser(ctx, u.ID); err != nil {
		if errors.Is(err, store.ErrInUse) {
			err = apierr.Conflict("该账号名下还有存储，请先删除这些存储")
		}
		s.record(ctx, r, audit.Entry{Action: audit.ActUserRemove, OK: false, Error: apierr.From(err).Message, Detail: map[string]any{"user_id": u.ID}})
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActUserRemove, OK: true, Detail: map[string]any{"user_id": u.ID, "username": u.Username}})
	noContent(w)
}

func (s *Server) hUserResetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password   string `json:"password"`
		MustChange bool   `json:"must_change_password"`
	}
	if !s.rewritePatch(w, r, &in, func() userPatchReq { return userPatchReq{Password: in.Password, MustChange: in.MustChange} }) {
		return
	}
}

func (s *Server) hUserResetTOTP(w http.ResponseWriter, r *http.Request) {
	s.rewritePatch(w, r, nil, func() userPatchReq { return userPatchReq{ResetTOTP: true} })
}

func (s *Server) hUserUnlock(w http.ResponseWriter, r *http.Request) {
	s.rewritePatch(w, r, nil, func() userPatchReq { return userPatchReq{Unlock: true} })
}

// rewritePatch 把独立的账号操作接口转成 PATCH /admin/users/{id} 的等价请求。
func (s *Server) rewritePatch(w http.ResponseWriter, r *http.Request, in any, mk func() userPatchReq) bool {
	if in != nil {
		if err := decode(r, in); err != nil {
			s.fail(w, r, err)
			return false
		}
	}
	b, _ := json.Marshal(mk())
	r2 := r.Clone(r.Context())
	r2.Body = io.NopCloser(strings.NewReader(string(b)))
	r2.ContentLength = int64(len(b))
	s.hUserUpdate(w, r2)
	return true
}

// ---------- 授权 ----------

// grant 是接口上的授权（统一命名空间路径 + 权限名）。
type grant struct {
	Path string      `json:"path"`
	Perm engine.Perm `json:"perm"`
}

func (s *Server) storageNames(ctx context.Context) (map[int64]string, error) {
	zero := int64(0)
	list, err := s.st.ListStorages(ctx, store.StorageFilter{RemoteID: &zero})
	if err != nil {
		return nil, err
	}
	m := make(map[int64]string, len(list))
	for _, x := range list {
		m[x.ID] = x.Name
	}
	return m, nil
}

func (s *Server) hGrants(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, found := s.targetUser(w, r)
	if !found {
		return
	}
	gs, err := s.st.ListGrants(ctx, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	names, err := s.storageNames(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []grant{}
	for _, g := range tokens.GrantsFromStore(gs, names) {
		out = append(out, grant{Path: g.Path, Perm: g.Perm})
	}
	ok(w, items(out, ""))
}

// grantsToStore 把统一路径授权换成「存储 ID + 存储内路径」（存储改名后授权仍然有效）。
func (s *Server) grantsToStore(ctx context.Context, in []grant) ([]store.Grant, error) {
	if len(in) > 1000 {
		return nil, apierr.BadRequest("授权最多 1000 条")
	}
	var out []store.Grant
	for _, g := range in {
		if g.Perm == engine.PermNone {
			continue
		}
		p, err := vfs.CleanPath(strings.TrimSpace(g.Path))
		if err != nil {
			return nil, apierr.Newf(apierr.CodeInvalidPath, "授权路径 %q 不正确", g.Path)
		}
		if p == "/" {
			return nil, apierr.BadRequest("请按存储授权（路径以 /<存储名> 开头），不能直接授权根目录")
		}
		first, rest, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		st, err := s.st.StorageByName(ctx, first)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, apierr.Newf(apierr.CodeNotFound, "存储 %s 不存在", first)
			}
			return nil, err
		}
		out = append(out, store.Grant{StorageID: st.ID, Path: "/" + rest, Perm: g.Perm.String()})
	}
	return out, nil
}

func (s *Server) hGrantsPut(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, found := s.targetUser(w, r)
	if !found {
		return
	}
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Items []grant `json:"items"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	gs, err := s.grantsToStore(ctx, in.Items)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.ReplaceGrants(ctx, u.ID, gs); err != nil {
		s.fail(w, r, err)
		return
	}
	s.eng.Invalidate()
	s.record(ctx, r, audit.Entry{Action: audit.ActGrantChange, OK: true, Detail: map[string]any{"user_id": u.ID, "username": u.Username, "count": len(gs)}})
	s.hGrants(w, r)
}

// ---------- 审计 ----------

// auditView 是审计记录（附界面使用的 time / user / result 字段，detail 为 JSON 文本）。
type auditView struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Time     time.Time `json:"time"`
	UserID   int64     `json:"user_id"`
	Username string    `json:"username,omitempty"`
	User     string    `json:"user,omitempty"`
	TokenID  int64     `json:"token_id,omitempty"`
	Source   string    `json:"source"`
	Action   string    `json:"action"`
	Path     string    `json:"path,omitempty"`
	Path2    string    `json:"path2,omitempty"`
	Size     int64     `json:"size,omitempty"`
	OK       bool      `json:"ok"`
	Result   string    `json:"result"`
	Error    string    `json:"error,omitempty"`
	IP       string    `json:"ip,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}

func viewAudit(e audit.Entry) auditView {
	v := auditView{ID: e.ID, At: e.At, Time: e.At, UserID: e.UserID, Username: e.Username, User: e.Username, TokenID: e.TokenID,
		Source: e.Source, Action: e.Action, Path: e.Path, Path2: e.Path2, Size: e.Size, OK: e.OK, Result: "ok", Error: e.Error, IP: e.IP}
	if !e.OK {
		v.Result = "failed"
	}
	if len(e.Detail) > 0 {
		b, _ := json.Marshal(e.Detail)
		v.Detail = string(b)
	}
	return v
}

// auditQuery 从查询参数解析审计条件：q（全文）、user（用户名）、user_id、token_id、source、action（前缀）、
// path（前缀）、ip、result（ok / failed）、from / to（RFC 3339）、cursor、limit。
func auditQuery(r *http.Request) (audit.Query, error) {
	q := r.URL.Query()
	aq := audit.Query{Username: q.Get("user"), Source: q.Get("source"), Action: q.Get("action"), Path: q.Get("path"), Text: q.Get("q"), IP: q.Get("ip")}
	if v := q.Get("user_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return aq, apierr.BadRequest("参数 user_id 必须是整数")
		}
		aq.UserID = &n
	}
	if v := q.Get("token_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return aq, apierr.BadRequest("参数 token_id 必须是整数")
		}
		aq.TokenID = n
	}
	switch q.Get("result") {
	case "ok", "success", "true":
		t := true
		aq.OK = &t
	case "failed", "fail", "false", "error":
		f := false
		aq.OK = &f
	}
	if t, err := qTime(r, "from"); err != nil {
		return aq, err
	} else if t != nil {
		aq.Since = *t
	}
	if t, err := qTime(r, "to"); err != nil {
		return aq, err
	} else if t != nil {
		aq.Until = *t
	}
	if c, err := qInt(r, "cursor", 0); err != nil {
		return aq, err
	} else {
		aq.Before = c
	}
	l, err := qLimit(r, 100)
	if err != nil {
		return aq, err
	}
	aq.Limit = l
	return aq, nil
}

func (s *Server) hAudit(w http.ResponseWriter, r *http.Request) {
	if s.opt.Audit == nil {
		ok(w, items([]auditView{}, ""))
		return
	}
	q, err := auditQuery(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, next, err := s.opt.Audit.List(r.Context(), q)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]auditView, 0, len(list))
	for _, e := range list {
		out = append(out, viewAudit(e))
	}
	nc := ""
	if next > 0 {
		nc = strconv.FormatInt(next, 10)
	}
	ok(w, items(out, nc))
}

func (s *Server) hAuditExport(w http.ResponseWriter, r *http.Request) {
	if s.opt.Audit == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "审计未启用"))
		return
	}
	q, err := auditQuery(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", contentDisposition("attachment", "lemuni-drive-audit-"+time.Now().Format("20060102-150405")+".csv"))
	h.Set("Cache-Control", "no-store")
	if err := s.opt.Audit.ExportCSV(r.Context(), w, q, 0); err != nil {
		s.log.Warn("导出审计失败", "err", errString(err))
	}
}

// ---------- 设置 ----------

// 设置键（settings 表）。
const (
	SettingTimezone     = "timezone"
	SettingUpdateCheck  = "update.check"
	SettingAutoUpdate   = "update.auto"
	SettingUserStorages = "users.allow_storages"
	SettingLocalRoots   = "local.allowed_roots"
	SettingTaskConc     = "transfer.concurrency"
	SettingLogLevel     = "log.level"
	SettingCacheMax     = "cache.max_size"
)

// Settings 是 GET/PATCH /api/v1/settings 的内容。
type Settings struct {
	TrashRetentionDays *int               `json:"trash_retention_days,omitempty"`
	Timezone           *string            `json:"timezone,omitempty"`
	UpdateCheck        *bool              `json:"update_check,omitempty"`
	AutoUpdate         *bool              `json:"auto_update,omitempty"`
	AllowUserStorages  *bool              `json:"allow_user_storages,omitempty"`
	LocalAllowedRoots  *[]string          `json:"local_allowed_roots,omitempty"`
	TaskConcurrency    *int               `json:"task_concurrency,omitempty"`
	LogLevel           *string            `json:"log_level,omitempty"`
	CacheMaxSize       *int64             `json:"cache_max_size,omitempty"`
	AIDefaultScope     *engine.TokenScope `json:"ai_default_scope,omitempty"`
}

func getSetting[T any](ctx context.Context, st *store.Store, key string, def T) *T {
	v := def
	if err := st.GetSetting(ctx, key, &v); err != nil {
		v = def
	}
	return &v
}

// LoadSettings 读当前设置（未设置的项给出默认值）。
func (s *Server) LoadSettings(ctx context.Context) Settings {
	sc := s.LocalAIScope(ctx)
	out := Settings{
		TrashRetentionDays: getSetting(ctx, s.st, engine.SettingTrashDays, engine.DefaultTrashDays),
		Timezone:           getSetting(ctx, s.st, SettingTimezone, ""),
		UpdateCheck:        getSetting(ctx, s.st, SettingUpdateCheck, true),
		AutoUpdate:         getSetting(ctx, s.st, SettingAutoUpdate, false),
		AllowUserStorages:  getSetting(ctx, s.st, SettingUserStorages, true),
		LocalAllowedRoots:  getSetting(ctx, s.st, SettingLocalRoots, []string{}),
		TaskConcurrency:    getSetting(ctx, s.st, SettingTaskConc, 4),
		LogLevel:           getSetting(ctx, s.st, SettingLogLevel, "info"),
		AIDefaultScope:     &sc,
	}
	if s.opt.Mounts != nil {
		_, max := s.opt.Mounts.CacheUsage()
		out.CacheMaxSize = &max
	} else {
		out.CacheMaxSize = getSetting(ctx, s.st, SettingCacheMax, int64(0))
	}
	return out
}

// LocalRoots 返回 local 驱动允许的根目录（管理员设置，spec §6.1）。
func LocalRoots(ctx context.Context, st *store.Store) []string {
	return *getSetting(ctx, st, SettingLocalRoots, []string{})
}

func (s *Server) hSettings(w http.ResponseWriter, r *http.Request) {
	ok(w, s.LoadSettings(r.Context()))
}

func (s *Server) hSettingsPatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	var in Settings
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	type kv struct {
		k string
		v any
	}
	var sets []kv
	if v := in.TrashRetentionDays; v != nil {
		if *v < 0 || *v > 3650 {
			s.fail(w, r, apierr.BadRequest("回收站保留天数在 0 到 3650 之间"))
			return
		}
		sets = append(sets, kv{engine.SettingTrashDays, *v})
	}
	if v := in.Timezone; v != nil {
		tz := strings.TrimSpace(*v)
		if tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				s.fail(w, r, apierr.Newf(apierr.CodeBadRequest, "时区 %q 不正确", tz))
				return
			}
		}
		sets = append(sets, kv{SettingTimezone, tz})
	}
	if v := in.UpdateCheck; v != nil {
		sets = append(sets, kv{SettingUpdateCheck, *v})
	}
	if v := in.AutoUpdate; v != nil {
		sets = append(sets, kv{SettingAutoUpdate, *v})
	}
	if v := in.AllowUserStorages; v != nil {
		sets = append(sets, kv{SettingUserStorages, *v})
	}
	if v := in.LocalAllowedRoots; v != nil {
		roots := []string{}
		for _, p := range *v {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if !filepath.IsAbs(p) {
				s.fail(w, r, apierr.Newf(apierr.CodeBadRequest, "本机目录 %q 必须是绝对路径", p))
				return
			}
			roots = append(roots, filepath.Clean(p))
		}
		if len(roots) > 100 {
			s.fail(w, r, apierr.BadRequest("本机目录白名单最多 100 条"))
			return
		}
		sets = append(sets, kv{SettingLocalRoots, roots})
	}
	if v := in.TaskConcurrency; v != nil {
		if *v < 1 || *v > 64 {
			s.fail(w, r, apierr.BadRequest("传输并发在 1 到 64 之间"))
			return
		}
		sets = append(sets, kv{SettingTaskConc, *v})
	}
	if v := in.LogLevel; v != nil {
		switch *v {
		case "debug", "info", "warn", "error":
		default:
			s.fail(w, r, apierr.BadRequest("日志级别只能是 debug、info、warn、error"))
			return
		}
		sets = append(sets, kv{SettingLogLevel, *v})
	}
	if v := in.CacheMaxSize; v != nil {
		if *v < 64<<20 {
			s.fail(w, r, apierr.BadRequest("缓存上限不能小于 64 MiB"))
			return
		}
		sets = append(sets, kv{SettingCacheMax, *v})
	}
	if v := in.AIDefaultScope; v != nil {
		sc := *v
		if err := tokens.NormalizeScope(&sc); err != nil {
			s.fail(w, r, err)
			return
		}
		sets = append(sets, kv{SettingAIDefaultScope, sc})
	}
	keys := make([]string, 0, len(sets))
	for _, x := range sets {
		if err := s.st.SetSetting(ctx, x.k, x.v); err != nil {
			s.fail(w, r, err)
			return
		}
		keys = append(keys, x.k)
	}
	if in.CacheMaxSize != nil && s.opt.Mounts != nil {
		s.opt.Mounts.SetCacheMaxSize(*in.CacheMaxSize)
	}
	if in.LocalAllowedRoots != nil {
		s.eng.Invalidate()
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActSettings, OK: true, Detail: map[string]any{"keys": keys}})
	if s.opt.OnSettings != nil {
		s.opt.OnSettings(keys)
	}
	ok(w, s.LoadSettings(ctx))
}
