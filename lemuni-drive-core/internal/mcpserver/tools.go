package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
)

// tool 是一个 MCP 工具的定义。
type tool struct {
	name  string
	title string
	zh    string // 中文说明
	en    string // 英文说明
	// schema 是完整的输入 JSON Schema（type=object，additionalProperties=false）。
	schema map[string]any

	readOnly    bool
	destructive bool
	idempotent  bool
	openWorld   bool // 访问存储以外的外部世界（如 upload_from_url）
	// write 写类工具：返回里带 audit_ids。
	write bool
	// manage 需要令牌带 manage 权限（存储增删改、挂载、定时任务、审计）。
	manage bool

	run func(c *call, args json.RawMessage) (*result, error)
}

func (t *tool) description() string {
	var b strings.Builder
	b.WriteString(t.zh)
	if t.manage {
		b.WriteString("（需要令牌带 manage 权限）")
	}
	b.WriteString("\n\nEnglish: ")
	b.WriteString(t.en)
	if t.manage {
		b.WriteString(" (requires the manage permission)")
	}
	return b.String()
}

// result 是工具的返回：Data 序列化成 JSON 文本与结构化内容；Images 附加图片（如二维码）。
type result struct {
	Data   any
	Images []*mcp.ImageContent
}

func ok(v any) (*result, error) { return &result{Data: v}, nil }

// call 是一次工具调用的上下文。
type call struct {
	ctx   context.Context
	cfg   *Config
	id    *api.MCPIdentity
	p     *engine.Principal
	audit *engine.AuditIDs
}

// identityFrom 取当次 HTTP 请求的身份（由 Handler 经 TokenInfo 传入）。
func identityFrom(req *mcp.CallToolRequest) *api.MCPIdentity {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return nil
	}
	m, _ := req.Extra.TokenInfo.Extra[identityExtra].(*api.MCPIdentity)
	if m == nil || m.Principal == nil || m.Principal.Token == nil {
		return nil
	}
	return m
}

// invoke 执行一次工具调用：取身份 → 权限前置检查 → 解析参数 → 执行 → 序列化结果。
func invoke(ctx context.Context, cfg *Config, t *tool, req *mcp.CallToolRequest) (res *mcp.CallToolResult) {
	defer func() {
		if r := recover(); r != nil {
			cfg.Log.Error("MCP 工具执行时崩溃", "tool", t.name, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			res = errResult(apierr.New(apierr.CodeInternal, ""))
		}
	}()
	m := identityFrom(req)
	if m == nil {
		return errResult(apierr.New(apierr.CodeUnauthorized, "无法确认身份，请重新连接"))
	}
	// 身份是当次请求的副本，工具里不会改动它；Source 一定是 mcp
	p := *m.Principal
	p.Source = engine.SourceMCP
	c := &call{cfg: cfg, id: m, p: &p}
	c.ctx, c.audit = engine.WithAuditIDs(ctx)
	if t.manage && !c.p.Token.Manage {
		return errResult(apierr.New(apierr.CodePermission, "令牌没有 manage 权限：存储增删改、挂载、定时任务与审计需要 manage"))
	}
	var args json.RawMessage
	if req.Params != nil {
		args = req.Params.Arguments
	}
	if len(bytes.TrimSpace(args)) == 0 || string(bytes.TrimSpace(args)) == "null" {
		args = json.RawMessage("{}")
	}
	out, err := t.run(c, args)
	if err != nil {
		e := apierr.From(err)
		if e.Internal() {
			cfg.Log.Error("MCP 工具内部错误", "tool", t.name, "err", e.Cause())
		}
		ids := c.audit.IDs()
		if t.write && len(ids) > 0 {
			e = e.WithDetail("audit_ids", ids)
		}
		return errResult(e)
	}
	data := out.Data
	if t.write {
		data = withAuditIDs(data, c.audit.IDs())
	}
	b, err := json.Marshal(data)
	if err != nil {
		cfg.Log.Error("MCP 结果序列化失败", "tool", t.name, "err", err)
		return errResult(apierr.New(apierr.CodeInternal, ""))
	}
	r := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
	var obj map[string]any
	if json.Unmarshal(b, &obj) == nil {
		r.StructuredContent = obj
	}
	for _, img := range out.Images {
		r.Content = append(r.Content, img)
	}
	return r
}

// withAuditIDs 把审计 ID 合并进结果对象。
func withAuditIDs(v any, ids []int64) any {
	if ids == nil {
		ids = []int64{}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		return map[string]any{"result": v, "audit_ids": ids}
	}
	m["audit_ids"] = ids
	return m
}

// errResult 把错误写成工具错误：{"error": {code, message, detail}}。内部错误只给固定说明。
func errResult(e *apierr.Error) *mcp.CallToolResult {
	b, _ := json.Marshal(map[string]any{"error": e})
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// decode 严格解析参数：不认识的参数直接报错（AI 拼错参数名时能立即发现）。
func decode(args json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		msg := err.Error()
		var se *json.SyntaxError
		var te *json.UnmarshalTypeError
		switch {
		case errors.As(err, &se):
			msg = "参数不是合法的 JSON"
		case errors.As(err, &te):
			msg = fmt.Sprintf("参数 %s 的类型不对（应为 %s）", te.Field, te.Type.String())
		case strings.HasPrefix(msg, "json: unknown field "):
			msg = "不认识的参数 " + strings.TrimPrefix(msg, "json: unknown field ")
		}
		return apierr.BadRequest("%s", msg)
	}
	return nil
}

// ---------- JSON Schema 构造 ----------

type props map[string]any

// d 拼中英文说明。
func d(zh, en string) string { return zh + " / " + en }

func obj(p props, required ...string) map[string]any {
	if p == nil {
		p = props{}
	}
	s := map[string]any{"type": "object", "properties": map[string]any(p), "additionalProperties": false}
	if len(required) > 0 {
		sort.Strings(required)
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func strMax(desc string, max int) map[string]any {
	return map[string]any{"type": "string", "description": desc, "maxLength": max}
}

func enum(desc string, vals ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": vals}
}

func integer(desc string, min, max int64) map[string]any {
	s := map[string]any{"type": "integer", "description": desc, "minimum": min}
	if max > 0 {
		s["maximum"] = max
	}
	return s
}

func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func strArr(desc string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "string"}}
}

func freeObj(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc, "additionalProperties": true}
}

// 常用参数。
var (
	pPath = func(what string) map[string]any {
		return str(d(what+"：统一命名空间路径，形如 /<存储名>/<路径>", what+": unified path like /<storage>/<path>"))
	}
	pLimit = func(def, max int) map[string]any {
		return integer(d(fmt.Sprintf("每页条数（默认 %d，最多 %d）", def, max), fmt.Sprintf("page size (default %d, max %d)", def, max)), 1, int64(max))
	}
	pCursor   = str(d("上一页返回的 next_cursor；不传表示第一页", "next_cursor from the previous page; omit for the first page"))
	pConflict = enum(d("目标已存在时的处理：error 报错（默认）、overwrite 覆盖、skip 跳过、rename 自动改名为「名字 (1)」",
		"what to do when the target exists: error (default), overwrite, skip, rename to \"name (1)\""), "error", "overwrite", "skip", "rename")
	pWait = integer(d("等待任务完成的秒数（0 表示不等，最多 600）；超时仍返回任务当前状态，之后可用 wait_task 继续等",
		"seconds to wait for the task to finish (0 = don't wait, max 600); on timeout the current state is returned, continue with wait_task"), 0, 600)
	pStorageRef = str(d("存储名（或存储 ID 的十进制字符串）", "storage name (or its numeric ID as a string)"))
	pInclude    = strArr(d("只处理匹配这些通配的文件（相对源目录，支持 * ? **）", "only files matching these globs (relative to the source, * ? ** supported)"))
	pExclude    = strArr(d("排除匹配这些通配的文件", "skip files matching these globs"))
	pMinSize    = integer(d("只处理不小于此字节数的文件", "only files of at least this many bytes"), 0, 0)
	pMaxSize    = integer(d("只处理不大于此字节数的文件（0 不限）", "only files of at most this many bytes (0 = no limit)"), 0, 0)
	pModAfter   = str(d("只处理在此时间之后修改的文件（RFC 3339）", "only files modified after this time (RFC 3339)"))
	pModBefore  = str(d("只处理在此时间之前修改的文件（RFC 3339）", "only files modified before this time (RFC 3339)"))
)

// allTools 返回全部工具（spec §13.2，一个不少）。
func allTools() []*tool {
	var out []*tool
	out = append(out, storageTools()...)
	out = append(out, fsTools()...)
	out = append(out, publicLinkTools()...)
	out = append(out, hostTools()...)
	out = append(out, taskTools()...)
	out = append(out, shareTools()...)
	out = append(out, trashTools()...)
	out = append(out, jobTools()...)
	out = append(out, mountTools()...)
	out = append(out, miscTools()...)
	return out
}

// ToolNames 返回全部工具名（文档与测试用）。
func ToolNames() []string {
	var out []string
	for _, t := range allTools() {
		out = append(out, t.name)
	}
	return out
}

// ---------- 通用检查 ----------

// owner 判断是否为本机所有者或管理员。
func (c *call) owner() bool { return c.p.LocalOwner || c.p.IsAdmin }

func notSupported(what string) error {
	return apierr.New(apierr.CodeNotSupported, what+"在这台机器上不可用")
}

// page 是分页返回。
type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func newPage[T any](items []T, next string) page[T] {
	if items == nil {
		items = []T{}
	}
	return page[T]{Items: items, NextCursor: next}
}
