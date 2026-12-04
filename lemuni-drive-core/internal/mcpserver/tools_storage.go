package mcpserver

import (
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"rsc.io/qr"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mount"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 存储与系统工具：list_drivers、list_storages、get_storage、add_storage、update_storage、remove_storage、
// test_storage、start_storage_login、poll_storage_login、get_quota、system_info。

func storageTools() []*tool {
	return []*tool{
		{
			name: "list_drivers", title: "列出驱动", readOnly: true,
			zh:     "列出可以添加的存储类型（驱动）及每种驱动的配置字段（key、类型、是否必填、是否密钥、可选值、显示条件 show_if、说明）。添加存储前先用它确定 driver 与 config 怎么填；auth 不为空的驱动需要扫码等交互登录（start_storage_login）；auth.webview_modes 里的登录方式需要图形客户端内嵌官方登录页，这里不能用，请选别的方式（扫码、粘贴 Cookie / 令牌）。",
			en:     "List the storage types (drivers) that can be added and each driver's config fields (key, type, required, secret, options, show_if, help). Use it before add_storage; drivers with a non-empty auth need an interactive login (start_storage_login); login modes listed in auth.webview_modes need a desktop or mobile client with an embedded browser and cannot be used here.",
			schema: obj(nil),
			run:    listDrivers,
		},
		{
			name: "list_storages", title: "列出存储", readOnly: true,
			zh:     "列出你能访问的全部存储：名字（路径的第一段）、驱动、状态（ok / auth_expired / error / disabled）、只读、你在该存储上的权限 my_perm、非密钥配置（密钥字段只显示 {\"set\":true}）。",
			en:     "List all storages you can access: name (first path segment), driver, status (ok / auth_expired / error / disabled), read-only flag, your permission my_perm and the non-secret config (secret fields show only {\"set\":true}).",
			schema: obj(nil),
			run:    listStorages,
		},
		{
			name: "get_storage", title: "查看存储", readOnly: true,
			zh:     "查看一个存储的详情（同 list_storages 的单项）。",
			en:     "Show one storage (same fields as an item of list_storages).",
			schema: obj(props{"storage": pStorageRef}, "storage"),
			run:    getStorage,
		},
		{
			name: "add_storage", title: "添加存储", write: true, manage: true,
			zh: "添加一个存储。driver 与 config 的字段见 list_drivers；密钥字段（如 AccessKey Secret、密码）直接放在 config 里，保存后加密、之后不可读回。" +
				"需要扫码登录的驱动（百度网盘、阿里云盘等）：先 start_storage_login（不传 storage，传 driver 与 config），让用户扫码，poll_storage_login 返回 done 后把 session 作为 auth_session 传给本工具。" +
				"添加前会校验配置并试打开一次。",
			en: "Add a storage. See list_drivers for driver and config fields; secret fields go into config and are stored encrypted (never readable again). " +
				"For drivers needing a QR login: call start_storage_login with driver and config first, let the user scan, and when poll_storage_login returns done pass its session as auth_session here.",
			schema: obj(props{
				"name":           strMax(d("存储名：字母、数字、汉字、_ . -，1–64 个字符，不区分大小写唯一；它就是路径的第一段", "storage name: letters, digits, CJK, _ . -, 1-64 chars, unique ignoring case; it becomes the first path segment"), 64),
				"driver":         str(d("驱动 ID（list_drivers 的 id）", "driver ID (id from list_drivers)")),
				"config":         freeObj(d("驱动配置：键为字段 key", "driver config keyed by field key")),
				"read_only":      boolean(d("只读：拒绝一切写入", "read-only: refuse all writes")),
				"hidden_from_ai": boolean(d("对 AI 隐藏：设置后 MCP 将完全看不到这个存储（包括你自己）", "hidden from AI: MCP (including you) will no longer see this storage")),
				"auth_session":   str(d("已完成的扫码登录会话（poll_storage_login 返回 done 时的 session）", "a finished login session (the session whose poll_storage_login returned done)")),
			}, "name", "driver"),
			run: addStorage,
		},
		{
			name: "update_storage", title: "修改存储", write: true, manage: true, idempotent: true,
			zh: "修改存储：改名（new_name）、改配置（config 只传要改的键；密钥字段不传表示保持原值）、只读、对 AI 隐藏、停用。" +
				"注意：改了端点类字段（如 endpoint、bucket、host）必须同时重新填写全部密钥字段，否则拒绝（防止把旧密钥带去别的地址）。",
			en: "Update a storage: rename (new_name), change config (only the keys to change; omitted secret fields keep their value), read_only, hidden_from_ai, disabled. " +
				"Changing an endpoint-like field (endpoint, bucket, host...) requires re-entering every secret field.",
			schema: obj(props{
				"storage":        pStorageRef,
				"new_name":       strMax(d("新名字", "new name"), 64),
				"config":         freeObj(d("要修改的配置键", "config keys to change")),
				"read_only":      boolean(d("只读", "read-only")),
				"hidden_from_ai": boolean(d("对 AI 隐藏（设为 true 后你将看不到它）", "hidden from AI (once true you can no longer see it)")),
				"disabled":       boolean(d("停用", "disabled")),
			}, "storage"),
			run: updateStorage,
		},
		{
			name: "remove_storage", title: "删除存储", write: true, manage: true, destructive: true,
			zh:     "从 LemuniDrive 里删除一个存储的连接配置（不会删除存储里的任何文件）。执行前请向用户确认。",
			en:     "Remove a storage's connection from LemuniDrive (files in the storage are not touched). Confirm with the user first.",
			schema: obj(props{"storage": pStorageRef}, "storage"),
			run:    removeStorage,
		},
		{
			name: "test_storage", title: "测试存储连接", readOnly: true,
			zh:     "测试存储的连通性与权限（列根目录、读容量等），返回 ok 或错误原因（如 auth_expired 需要重新登录）。",
			en:     "Test connectivity and permissions of a storage; returns ok or the reason (e.g. auth_expired means the login has to be renewed).",
			schema: obj(props{"storage": pStorageRef}, "storage"),
			run:    testStorage,
		},
		{
			name: "start_storage_login", title: "开始扫码登录", manage: true,
			zh: "开始存储的交互登录（扫码、设备码等）。对已有存储传 storage（重新登录，用于 auth_expired）；添加新存储前传 driver 与 config（如 login_mode）。" +
				"返回 session、当前步骤 step 与 user_message。step.kind=qrcode 时必须由人用手机 App 扫码：把 qr_text（终端二维码）或 qr_content 原样展示给用户，并告诉用户 user_message 里的说明；" +
				"然后每隔 step.poll_after_seconds 秒调用 poll_storage_login，直到 done / failed / expired。你不能替用户扫码或确认。",
			en: "Start an interactive login (QR code, device code...). Pass storage to re-login an existing storage, or driver and config before adding a new one. " +
				"Returns session, the current step and user_message. When step.kind=qrcode a human must scan it with the phone app: show qr_text (terminal QR) or qr_content to the user with user_message, " +
				"then call poll_storage_login every step.poll_after_seconds until done / failed / expired. You cannot scan or confirm on the user's behalf.",
			schema: obj(props{
				"storage": pStorageRef,
				"driver":  str(d("驱动 ID（添加新存储前登录时）", "driver ID (when logging in before adding)")),
				"config":  freeObj(d("已填写的配置（如登录方式 login_mode）", "config filled so far (e.g. login_mode)")),
			}),
			run: startLogin,
		},
		{
			name: "poll_storage_login", title: "查询扫码登录", manage: true,
			zh: "推进交互登录：查询扫码状态（waiting_scan / scanned 等），或在 step.kind=input 时用 inputs 提交用户提供的字段（如短信验证码）。返回 done 时：已有存储自动恢复；新存储把 session 作为 auth_session 交给 add_storage。",
			en: "Advance an interactive login: poll the scan state, or submit user-provided fields via inputs when step.kind=input. On done an existing storage is restored automatically; for a new storage pass session as auth_session to add_storage.",
			schema: obj(props{
				"session": str(d("start_storage_login 返回的 session", "session from start_storage_login")),
				"inputs":  map[string]any{"type": "object", "description": d("step.kind=input 时用户填写的字段值", "field values entered by the user when step.kind=input"), "additionalProperties": map[string]any{"type": "string"}},
			}, "session"),
			run: pollLogin,
		},
		{
			name: "get_quota", title: "查看容量", readOnly: true,
			zh:     "查看存储容量：total / used / free / trash（字节，未知为 -1）。path 为存储或其下任意路径。",
			en:     "Show storage capacity: total / used / free / trash in bytes (-1 when unknown). path is a storage or any path in it.",
			schema: obj(props{"path": pPath("存储或其下的路径")}, "path"),
			run:    getQuota,
		},
		{
			name: "system_info", title: "系统信息", readOnly: true,
			zh:     "LemuniDrive 版本、运行系统，以及你本次调用的身份与权限范围（可访问的存储路径与权限、本机目录、是否有 manage / purge）。不确定能做什么时先调用它。",
			en:     "LemuniDrive version, OS, and your identity and permission scope for this call (storage paths and permissions, host folders, manage / purge). Call it first when unsure what you may do.",
			schema: obj(nil),
			run:    systemInfo,
		},
	}
}

type driverView struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	NameEN    string        `json:"name_en"`
	Group     string        `json:"group"`
	Fields    []vfs.Field   `json:"fields"`
	Auth      *vfs.AuthInfo `json:"auth,omitempty"`
	AdminOnly bool          `json:"admin_only,omitempty"`
	Network   bool          `json:"network"`
}

func listDrivers(c *call, args json.RawMessage) (*result, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	var out []driverView
	for _, drv := range vfs.Drivers() {
		info := drv.Info()
		if info.Hidden || (info.AdminOnly && !c.owner()) {
			continue
		}
		out = append(out, driverView{ID: info.ID, Name: info.Name, NameEN: info.NameEN, Group: info.Group, Fields: info.Fields,
			Auth: info.Auth, AdminOnly: info.AdminOnly, Network: info.Network})
	}
	return ok(newPage(out, ""))
}

// visibleStorages 返回当前身份能看到的存储（对 AI 隐藏的一律去掉，双重保险）。
func (c *call) visibleStorages() ([]engine.StorageInfo, error) {
	list, err := c.cfg.Engine.Storages().List(c.ctx, c.p)
	if err != nil {
		return nil, err
	}
	out := list[:0:0]
	for _, s := range list {
		if s.HiddenAI {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

// findStorage 按名字（不区分大小写）或 ID 找存储。
func (c *call) findStorage(ref string) (engine.StorageInfo, error) {
	ref = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "/"))
	if ref == "" {
		return engine.StorageInfo{}, apierr.BadRequest("缺少 storage")
	}
	list, err := c.visibleStorages()
	if err != nil {
		return engine.StorageInfo{}, err
	}
	for _, s := range list {
		if strings.EqualFold(s.Name, ref) {
			return s, nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for _, s := range list {
			if s.ID == id && s.Remote == 0 {
				return s, nil
			}
		}
	}
	return engine.StorageInfo{}, apierr.NotFound("存储 " + ref)
}

func listStorages(c *call, args json.RawMessage) (*result, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	list, err := c.visibleStorages()
	if err != nil {
		return nil, err
	}
	return ok(newPage(list, ""))
}

type storageRef struct {
	Storage string `json:"storage"`
}

func getStorage(c *call, args json.RawMessage) (*result, error) {
	var in storageRef
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	s, err := c.findStorage(in.Storage)
	if err != nil {
		return nil, err
	}
	return ok(s)
}

func addStorage(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Name        string         `json:"name"`
		Driver      string         `json:"driver"`
		Config      map[string]any `json:"config"`
		ReadOnly    *bool          `json:"read_only"`
		HiddenAI    *bool          `json:"hidden_from_ai"`
		AuthSession string         `json:"auth_session"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Driver == "" {
		return nil, apierr.BadRequest("缺少 driver")
	}
	name := strings.TrimSpace(in.Name)
	info, err := c.cfg.Engine.Storages().Add(c.ctx, c.p, engine.StorageInput{Name: &name, Driver: in.Driver, Config: in.Config,
		ReadOnly: in.ReadOnly, HiddenAI: in.HiddenAI, AuthSession: in.AuthSession})
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"storage": info})
}

func updateStorage(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Storage  string         `json:"storage"`
		NewName  *string        `json:"new_name"`
		Config   map[string]any `json:"config"`
		ReadOnly *bool          `json:"read_only"`
		HiddenAI *bool          `json:"hidden_from_ai"`
		Disabled *bool          `json:"disabled"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	s, err := c.findStorage(in.Storage)
	if err != nil {
		return nil, err
	}
	if s.Remote != 0 {
		return nil, apierr.New(apierr.CodeNotSupported, "远程服务器上的存储需要在服务器上修改")
	}
	info, err := c.cfg.Engine.Storages().Update(c.ctx, c.p, s.ID, engine.StorageInput{Name: in.NewName, Config: in.Config,
		ReadOnly: in.ReadOnly, HiddenAI: in.HiddenAI, Disabled: in.Disabled})
	if err != nil {
		return nil, err
	}
	if info.HiddenAI {
		// 已对 AI 隐藏：不再返回它的详情
		return ok(map[string]any{"updated": true, "hidden_from_ai": true})
	}
	return ok(map[string]any{"storage": info})
}

func removeStorage(c *call, args json.RawMessage) (*result, error) {
	var in storageRef
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	s, err := c.findStorage(in.Storage)
	if err != nil {
		return nil, err
	}
	if s.Remote != 0 {
		return nil, apierr.New(apierr.CodeNotSupported, "远程服务器上的存储需要在服务器上删除")
	}
	if err := c.cfg.Engine.Storages().Remove(c.ctx, c.p, s.ID); err != nil {
		return nil, err
	}
	return ok(map[string]any{"removed": s.Name})
}

func testStorage(c *call, args json.RawMessage) (*result, error) {
	var in storageRef
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	s, err := c.findStorage(in.Storage)
	if err != nil {
		return nil, err
	}
	if s.Remote != 0 {
		// 远程存储：列一次根目录即可确认连通
		if _, err := c.cfg.Engine.Stat(c.ctx, c.p, "/"+remoteName(c, s.Remote)+"/"+s.Name); err != nil {
			return nil, err
		}
		return ok(map[string]any{"ok": true, "storage": s.Name})
	}
	if err := c.cfg.Engine.Storages().Test(c.ctx, c.p, s.ID); err != nil {
		return nil, err
	}
	return ok(map[string]any{"ok": true, "storage": s.Name})
}

func remoteName(c *call, id int64) string {
	if c.cfg.Store == nil {
		return ""
	}
	if r, err := c.cfg.Store.RemoteByID(c.ctx, id); err == nil {
		return r.Name
	}
	return ""
}

// stepView 是给 AI 的交互登录步骤。
type stepView struct {
	Kind             string      `json:"kind"`
	Status           string      `json:"status,omitempty"`
	QRContent        string      `json:"qr_content,omitempty"`
	QRText           string      `json:"qr_text,omitempty"`
	HasQRImage       bool        `json:"has_qr_image,omitempty"`
	URL              string      `json:"url,omitempty"`
	UserCode         string      `json:"user_code,omitempty"`
	Fields           []vfs.Field `json:"fields,omitempty"`
	Message          string      `json:"message,omitempty"`
	ExpiresAt        *time.Time  `json:"expires_at,omitempty"`
	PollAfterSeconds int         `json:"poll_after_seconds,omitempty"`
}

func viewStep(st vfs.AuthStep) (stepView, []*mcp.ImageContent, string) {
	v := stepView{Kind: st.Kind, Status: st.Status, QRContent: st.QRContent, URL: st.URL, UserCode: st.UserCode, Fields: st.Fields, Message: st.Message}
	if !st.ExpiresAt.IsZero() {
		t := st.ExpiresAt
		v.ExpiresAt = &t
	}
	if st.PollAfter > 0 {
		v.PollAfterSeconds = int((st.PollAfter + time.Second - 1) / time.Second)
	} else if st.Kind == "qrcode" || st.Kind == "url" {
		v.PollAfterSeconds = 2
	}
	var imgs []*mcp.ImageContent
	if st.Kind == "qrcode" && st.QRContent != "" {
		if code, err := qr.Encode(st.QRContent, qr.L); err == nil {
			v.QRText = qrText(code)
			code.Scale = 6
			imgs = append(imgs, &mcp.ImageContent{Data: code.PNG(), MIMEType: "image/png"})
		}
	}
	if st.QRImage != "" {
		// 驱动给的二维码图片（data: URL）：只附加 PNG / JPEG，不把任意内容转给客户端
		if mt, data, ok := parseDataImage(st.QRImage); ok {
			imgs = append(imgs, &mcp.ImageContent{Data: data, MIMEType: mt})
			v.HasQRImage = true
		}
	}
	msg := ""
	switch st.Kind {
	case "qrcode":
		if v.QRText != "" || v.HasQRImage {
			msg = "请用对应 App（如百度网盘 / 阿里云盘手机 App）扫描二维码并在手机上确认登录。二维码已作为图片附在结果里；在终端里可以直接显示 qr_text（深色背景终端显示效果最好）。扫码后告诉我，我会继续查询登录状态。"
		}
	case "url":
		msg = "请在浏览器里打开下面的地址完成授权"
		if v.UserCode != "" {
			msg += "，并输入代码 " + v.UserCode
		}
		msg += "：" + v.URL
	case "input":
		msg = "需要用户提供以下信息（例如短信验证码），请向用户询问后用 poll_storage_login 的 inputs 提交。"
	case "done":
		msg = "登录成功。"
	case "expired":
		msg = "二维码或授权已过期，请重新调用 start_storage_login。"
	case "failed":
		msg = "登录失败。"
	}
	if st.Message != "" {
		if msg != "" {
			msg += " "
		}
		msg += st.Message
	}
	return v, imgs, msg
}

// qrText 用半高块字符画二维码（浅色模块画实心，适合深色背景终端；外围留 2 格静区）。
func qrText(c *qr.Code) string {
	const quiet = 2
	n := c.Size + quiet*2
	black := func(x, y int) bool {
		x, y = x-quiet, y-quiet
		if x < 0 || y < 0 || x >= c.Size || y >= c.Size {
			return false
		}
		return c.Black(x, y)
	}
	var b strings.Builder
	for y := 0; y < n; y += 2 {
		for x := 0; x < n; x++ {
			top, bot := !black(x, y), y+1 < n && !black(x, y+1)
			if y+1 >= n {
				bot = true
			}
			switch {
			case top && bot:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bot:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func parseDataImage(s string) (string, []byte, bool) {
	for _, mt := range []string{"image/png", "image/jpeg"} {
		prefix := "data:" + mt + ";base64,"
		if strings.HasPrefix(s, prefix) {
			data, err := decodeB64(s[len(prefix):])
			if err != nil || len(data) > 2<<20 {
				return "", nil, false
			}
			return mt, data, true
		}
	}
	return "", nil, false
}

func startLogin(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Storage string         `json:"storage"`
		Driver  string         `json:"driver"`
		Config  map[string]any `json:"config"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	var id int64
	if in.Storage != "" {
		s, err := c.findStorage(in.Storage)
		if err != nil {
			return nil, err
		}
		if s.Remote != 0 {
			return nil, apierr.New(apierr.CodeNotSupported, "远程服务器上的存储需要在服务器上重新登录")
		}
		id = s.ID
	} else if in.Driver == "" {
		return nil, apierr.BadRequest("请传 storage（重新登录已有存储）或 driver（添加前登录）")
	}
	sess, st, err := c.cfg.Engine.Storages().StartLogin(c.ctx, c.p, id, in.Driver, in.Config)
	if err != nil {
		return nil, err
	}
	v, imgs, msg := viewStep(st)
	return &result{Data: map[string]any{"session": sess, "step": v, "user_message": msg}, Images: imgs}, nil
}

func pollLogin(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Session string            `json:"session"`
		Inputs  map[string]string `json:"inputs"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Session == "" {
		return nil, apierr.BadRequest("缺少 session")
	}
	st, err := c.cfg.Engine.Storages().PollLogin(c.ctx, c.p, in.Session, in.Inputs)
	if err != nil {
		return nil, err
	}
	v, imgs, msg := viewStep(st)
	out := map[string]any{"session": in.Session, "step": v, "user_message": msg}
	if st.Kind == "done" {
		out["next"] = "已有存储：已自动恢复；新存储：把 session 作为 auth_session 传给 add_storage。"
	}
	// 二维码没变时不必每次都附图
	if st.Status != "" && st.Status != "waiting_scan" {
		imgs = nil
	}
	return &result{Data: out, Images: imgs}, nil
}

func getQuota(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	q, err := c.cfg.Engine.Quota(c.ctx, c.p, in.Path)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"path": in.Path, "quota": q})
}

func systemInfo(c *call, args json.RawMessage) (*result, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	who := map[string]any{
		"username":    c.p.Username,
		"local_owner": c.p.LocalOwner,
		"admin":       c.p.IsAdmin,
		"via":         map[bool]string{true: "local_stdio", false: "remote_http"}[c.id.Local],
		"scope":       c.p.Token,
	}
	if c.id.Token != nil {
		who["token_id"] = c.id.Token.ID
		who["token_name"] = c.id.Token.Name
		if !c.id.Token.Expires.IsZero() {
			who["token_expires_at"] = c.id.Token.Expires
		}
	} else {
		who["token"] = "本机默认 AI 权限 / local default AI scope"
	}
	caps := map[string]bool{
		"transfer": c.cfg.Tasks != nil,
		"jobs":     c.cfg.Jobs != nil,
		"mount":    c.cfg.Mounts != nil,
		"host":     c.p.HostAllowed(),
	}
	out := map[string]any{
		"product":  version.Product,
		"version":  version.Version,
		"commit":   version.Commit,
		"os":       runtime.GOOS,
		"arch":     runtime.GOARCH,
		"now":      time.Now().Format(time.RFC3339),
		"identity": who,
		"features": caps,
		"limits": map[string]any{
			"read_file_max_bytes":  MaxReadBytes,
			"write_file_max_bytes": MaxReadBytes,
			"wait_task_max_secs":   600,
			"page_max_items":       1000,
			"requests_per_minute":  300,
		},
	}
	if c.owner() {
		out["hostname"] = host
		if c.cfg.Mounts != nil {
			out["mount_backends"] = mount.Backends()
		}
	}
	return ok(out)
}
