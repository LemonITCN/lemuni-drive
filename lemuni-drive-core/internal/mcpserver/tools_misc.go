package mcpserver

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
)

// 远程服务器：list_remotes（只读；添加服务器需要人输入两步验证码，不开放给 AI）。
// 审计：query_audit（需要 manage）。

func miscTools() []*tool {
	return []*tool{
		{
			name: "list_remotes", title: "列出远程服务器", readOnly: true,
			zh:     "列出已添加的远程 LemuniDrive 服务器（名字、地址、状态、是否管理员）。服务器上的存储在 /<服务器名>/ 下，可以像本地存储一样使用。添加服务器需要用户本人输入密码与两步验证码，不能由 AI 完成。",
			en:     "List remote LemuniDrive servers (name, URL, status, admin). Their storages appear under /<server>/ and work like local ones. Adding a server needs the user's password and 2FA code and cannot be done by AI.",
			schema: obj(nil),
			run:    listRemotes,
		},
		{
			name: "query_audit", title: "查询审计", readOnly: true, manage: true,
			zh: "查询审计日志（登录、存储增删改、文件写入 / 删除 / 移动 / 下载 / 分享、挂载、定时任务等），新的在前。可按动作前缀（如 fs. 、storage.）、路径前缀、用户名、来源（local / web / client / mcp / job）、结果、时间范围、关键字过滤。" +
				"非管理员只能看到自己的记录。",
			en: "Query the audit log (logins, storage changes, file writes / deletes / moves / downloads / shares, mounts, jobs...), newest first. Filter by action prefix (fs., storage.), path prefix, username, source (local / web / client / mcp / job), result, time range and text. " +
				"Non-admins only see their own records.",
			schema: obj(props{
				"action":   str(d("动作前缀，如 fs.delete、fs.、storage.", "action prefix such as fs.delete, fs., storage.")),
				"path":     str(d("路径前缀", "path prefix")),
				"username": str(d("用户名", "username")),
				"source":   enum(d("来源", "source"), "local", "web", "client", "mcp", "job", "system"),
				"ok":       boolean(d("只看成功（true）或失败（false）", "only successes (true) or failures (false)")),
				"text":     str(d("在路径、错误与详情里包含的文字", "text contained in path, error or detail")),
				"since":    str(d("起始时间（含，RFC 3339）", "from (inclusive, RFC 3339)")),
				"until":    str(d("结束时间（不含，RFC 3339）", "until (exclusive, RFC 3339)")),
				"limit":    pLimit(100, 1000),
				"cursor":   pCursor,
			}),
			run: queryAudit,
		},
	}
}

type remoteView struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	URL           string    `json:"url"`
	Username      string    `json:"username"`
	Status        string    `json:"status"`
	StatusMsg     string    `json:"status_message,omitempty"`
	ServerVersion string    `json:"server_version,omitempty"`
	IsAdmin       bool      `json:"is_admin"`
	LastSync      time.Time `json:"last_sync,omitzero"`
	Path          string    `json:"path"`
}

func listRemotes(c *call, args json.RawMessage) (*result, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	// 远程服务器只属于本机所有者 / 管理员（与 internal/engine 的可见规则一致）
	if !c.owner() || c.cfg.Store == nil {
		return ok(newPage([]remoteView{}, ""))
	}
	list, err := c.cfg.Store.ListRemotes(c.ctx)
	if err != nil {
		return nil, err
	}
	var out []remoteView
	for _, r := range list {
		out = append(out, remoteView{ID: r.ID, Name: r.Name, URL: r.URL, Username: r.Username, Status: r.Status, StatusMsg: r.StatusMsg,
			ServerVersion: r.ServerVersion, IsAdmin: r.IsAdmin, LastSync: r.LastSync, Path: "/" + r.Name})
	}
	return ok(newPage(out, ""))
}

func queryAudit(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Action   string `json:"action"`
		Path     string `json:"path"`
		Username string `json:"username"`
		Source   string `json:"source"`
		OK       *bool  `json:"ok"`
		Text     string `json:"text"`
		Since    string `json:"since"`
		Until    string `json:"until"`
		Limit    int    `json:"limit"`
		Cursor   string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if c.cfg.Engine == nil || c.cfg.Store == nil {
		return nil, notSupported("审计")
	}
	q := audit.Query{Action: in.Action, Path: in.Path, Username: in.Username, Source: in.Source, OK: in.OK, Text: in.Text,
		Limit: clampLimit(in.Limit, 100, 1000)}
	if t, err := parseTime("since", in.Since); err != nil {
		return nil, err
	} else if t != nil {
		q.Since = *t
	}
	if t, err := parseTime("until", in.Until); err != nil {
		return nil, err
	} else if t != nil {
		q.Until = *t
	}
	if in.Cursor != "" {
		n, err := strconv.ParseInt(in.Cursor, 10, 64)
		if err != nil || n <= 0 {
			return nil, apierr.BadRequest("cursor 不正确")
		}
		q.Before = n
	}
	if !c.owner() {
		uid := c.p.UserID
		q.UserID = &uid
	}
	al := audit.New(c.cfg.Store)
	hidden := c.hiddenNames()
	var out []audit.Entry
	next := int64(0)
	// 涉及「对 AI 隐藏」存储的记录不返回；被过滤掉的不占页，最多多翻几页
	for range 10 {
		list, nx, err := al.List(c.ctx, q)
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			if len(out) >= q.Limit {
				break
			}
			next = e.ID
			if hidden[firstSeg(e.Path)] || hidden[firstSeg(e.Path2)] {
				continue
			}
			out = append(out, e)
		}
		if nx == 0 || len(out) >= q.Limit {
			if nx == 0 && len(out) < q.Limit {
				next = 0
			}
			break
		}
		q.Before = nx
		next = nx
	}
	nc := ""
	if next > 0 {
		nc = strconv.FormatInt(next, 10)
	}
	return ok(newPage(out, nc))
}
