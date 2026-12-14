// Package onedrive 是 OneDrive 驱动（个人版、工作或学校账户、世纪互联版，docs/drivers/onedrive.md），
// 按 Microsoft Graph v1.0 官方文档实现（2026-12 查证）。
//
// 登录：用户在 Microsoft Entra（Azure AD）里注册自己的应用，填 client_id（公共客户端不需要 client_secret）：
//   - device_code：设备码流程（默认），界面显示链接与代码，用户在任意设备的浏览器里登录确认；
//   - auth_code：授权码 + PKCE，用户打开授权页登录后把跳转到的地址粘贴回来（应用没开「允许公共客户端流」时用）。
//
// OneDrive 支持按路径寻址（/root:/a/b:），不需要「路径 → ID」缓存。refresh_token 会轮换，新令牌先 SaveConfig 再用。
package onedrive

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	modeDevice = "device_code"
	modeCode   = "auth_code"

	defaultRedirect = "http://localhost"
)

// region 是一个云环境的登录与 Graph 地址。
type region struct {
	Login string // https://login.microsoftonline.com
	Graph string // https://graph.microsoft.com
}

var (
	regMu   sync.RWMutex
	regions = map[string]region{
		"global": {Login: "https://login.microsoftonline.com", Graph: "https://graph.microsoft.com"},
		"china":  {Login: "https://login.chinacloudapi.cn", Graph: "https://microsoftgraph.chinacloudapi.cn"},
	}
)

func regionOf(cfg vfs.Config) (region, string, error) {
	name := cfg.String("region")
	if name == "" {
		name = "global"
	}
	regMu.RLock()
	r, ok := regions[name]
	regMu.RUnlock()
	if !ok {
		return region{}, "", vfs.Errorf("config", "", vfs.ErrInvalidConfig, "云环境「%s」不正确", name)
	}
	return r, name, nil
}

var tenantRe = regexp.MustCompile(`^[A-Za-z0-9.\-]{1,128}$`)

func provider(cfg vfs.Config) (*oauthflow.Provider, error) {
	r, _, err := regionOf(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.String("client_id") == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "请先填写应用的 client_id（在 Microsoft Entra「应用注册」里创建）")
	}
	tenant := cfg.String("tenant")
	if tenant == "" {
		tenant = "common"
	}
	if !tenantRe.MatchString(tenant) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "租户「%s」不正确", tenant)
	}
	redirect := cfg.String("redirect_uri")
	if redirect == "" {
		redirect = defaultRedirect
	}
	base := r.Login + "/" + tenant + "/oauth2/v2.0"
	return &oauthflow.Provider{
		Name: "OneDrive", AuthURL: base + "/authorize", TokenURL: base + "/token", DeviceURL: base + "/devicecode",
		ClientID: cfg.String("client_id"), ClientSecret: cfg.Raw("client_secret"),
		Scopes:      []string{"Files.ReadWrite.All", "User.Read", "offline_access"},
		RedirectURI: redirect, RefreshScope: true,
		AuthParams: map[string][]string{"prompt": {"select_account"}},
	}, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

var (
	_ vfs.Driver        = driver{}
	_ vfs.Authenticator = driver{}
)

func (driver) Info() vfs.DriverInfo {
	codeOnly := map[string]any{"login_mode": modeCode}
	return vfs.DriverInfo{
		ID: "onedrive", Name: "OneDrive", NameEN: "OneDrive", Group: "netdisk", Network: true, Icon: "onedrive",
		Links: []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		Auth: &vfs.AuthInfo{Modes: []string{modeDevice, modeCode}, ModeField: "login_mode",
			ModeActions: map[string]string{modeDevice: vfs.ModeActionDevice, modeCode: vfs.ModeActionAuthorize}},
		// 两种方式授权完成时都查 Graph /me，填写账户（邮箱或显示名）。
		AccountField: "account",
		Fields: []vfs.Field{
			{Key: "region", Label: "云环境", LabelEN: "Cloud", Type: "select", Default: "global", Endpoint: true,
				Options: []vfs.Option{
					{Value: "global", Label: "国际版（个人、工作或学校账户）", LabelEN: "Global (personal, work or school)"},
					{Value: "china", Label: "世纪互联版（中国）", LabelEN: "Operated by 21Vianet (China)"},
				},
				Help: "账户所在的微软云。国际版：onedrive.live.com 的个人账户与绝大多数工作或学校账户（Microsoft 365），应用在 portal.azure.com 注册；" +
					"世纪互联版：由世纪互联运营的中国版 Microsoft 365（登录地址是 login.partner.microsoftonline.cn），应用要在 portal.azure.cn 注册。两边的账户与应用不通用。",
				HelpEN: "The Microsoft cloud of the account. Global: personal accounts and most work or school (Microsoft 365) accounts, apps registered at portal.azure.com. " +
					"21Vianet: Microsoft 365 operated by 21Vianet in China, apps registered at portal.azure.cn. Accounts and apps do not cross over."},
			{Key: "client_id", Label: "应用 ID（client_id）", LabelEN: "Application (client) ID", Type: "text", Required: true, Endpoint: true,
				Help: "在 Azure 门户（世纪互联版用 portal.azure.cn）→ Microsoft Entra ID → 应用注册 → 新注册：" +
					"支持的账户类型选「任何组织目录中的帐户和个人 Microsoft 帐户」；在「身份验证」里添加平台「移动和桌面应用程序」，" +
					"重定向 URI 填 http://localhost，并把「允许公共客户端流」设为「是」（设备码登录需要）；" +
					"在「API 权限」里添加 Microsoft Graph 委托权限 Files.ReadWrite.All、User.Read、offline_access。" +
					"然后把概述页的「应用程序(客户端) ID」填到这里。",
				HelpEN: "Register an app in Microsoft Entra ID (App registrations): any organizational directory and personal accounts; " +
					"add the Mobile and desktop platform with redirect URI http://localhost, enable public client flows; " +
					"add delegated Microsoft Graph permissions Files.ReadWrite.All, User.Read, offline_access. Paste the Application (client) ID here."},
			{Key: "client_secret", Label: "客户端密码", LabelEN: "Client secret", Type: "password", Secret: true, Advanced: true,
				Help:   "公共客户端（按上面的说明注册）留空。只有把应用注册成 Web 平台时才需要填「证书和密码」里创建的客户端密码。",
				HelpEN: "Leave empty for a public client registered as described above. Only apps registered as a Web platform need the secret from Certificates & secrets."},
			{Key: "login_mode", Label: "登录方式", LabelEN: "Sign-in method", Type: "select", Required: true, Default: modeDevice,
				Options: []vfs.Option{
					{Value: modeDevice, Label: "设备码（推荐）", LabelEN: "Device code (recommended)"},
					{Value: modeCode, Label: "授权码（粘贴跳转地址）", LabelEN: "Authorization code (paste redirected URL)"},
				},
				Help: "设备码：打开微软的验证页面输入代码并登录，适合任何界面。授权码：打开授权页登录后，浏览器会跳转到 http://localhost 打不开的页面，" +
					"把地址栏里的完整地址粘贴回来；应用没有开启「允许公共客户端流」时用这种。",
				HelpEN: "Device code: open Microsoft's verification page, enter the code and sign in; works everywhere. Authorization code: sign in on the authorization page, " +
					"then paste back the http://localhost address the browser lands on; use it when public client flows are not enabled for the app."},
			{Key: "redirect_uri", Label: "重定向 URI", LabelEN: "Redirect URI", Type: "text", Default: defaultRedirect, Advanced: true, ShowIf: codeOnly,
				Help:   "授权码登录后浏览器跳转的地址，必须与应用注册「身份验证」里填的重定向 URI 完全一致。默认 http://localhost。",
				HelpEN: "Where the browser goes after authorization code sign-in. Must exactly match the redirect URI in the app registration (Authentication). Default http://localhost."},
			{Key: "tenant", Label: "租户", LabelEN: "Tenant", Type: "text", Default: "common", Advanced: true, Endpoint: true,
				Help:   "common（默认，个人与工作学校账户都可以）、consumers（只允许个人账户）、organizations，或公司的租户 ID / 域名。",
				HelpEN: "common (default, personal and work or school accounts), consumers (personal only), organizations, or a company tenant ID / domain."},
			{Key: "drive_id", Label: "Drive ID", LabelEN: "Drive ID", Type: "text", Advanced: true,
				Help:   "留空表示自己的 OneDrive。要使用 SharePoint 文档库等其他驱动器时填它的 drive ID（可在 Graph Explorer 里查 /sites/{站点}/drives）。",
				HelpEN: "Empty means your own OneDrive. Enter a drive ID to use another drive such as a SharePoint library (list them with /sites/{site}/drives in Graph Explorer)."},
			{Key: "root_path", Label: "根目录", LabelEN: "Root folder", Type: "text", Advanced: true, Placeholder: "/备份",
				Help:   "只使用 OneDrive 里的这个文件夹，例如 /备份；留空为整个 OneDrive。",
				HelpEN: "Use only this OneDrive folder, for example /Backup. Empty means the whole drive."},
			{Key: "account", Label: "微软账户", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "授权的微软账户（邮箱或显示名），授权后自动填写，只用于显示「已登录：<账户>」。", HelpEN: "The authorized Microsoft account (email or display name), filled in after sign-in; for display only."},
			{Key: oauthflow.KeyRefreshToken, Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true,
				Help: "授权后自动填写的长期令牌，加密保存，用来续期 Access Token。失效时重新登录即可。", HelpEN: "Long-lived token filled in after authorization, stored encrypted and used to renew the access token. Sign in again if it stops working."},
			{Key: oauthflow.KeyAccessToken, Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true,
				Help: "授权后自动填写的短期访问令牌（约 1 小时有效），过期前自动续期。", HelpEN: "Short-lived access token (about 1 hour) filled in after authorization and renewed automatically."},
			{Key: oauthflow.KeyExpiresAt, Label: "令牌过期时间", LabelEN: "Token expiry", Type: "number", FromAuth: true, Advanced: true,
				Help: "Access Token 的过期时间（Unix 秒），自动维护。", HelpEN: "Unix time when the access token expires; maintained automatically."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		CaseInsensitive: true,
		// 上传会话要求在 Content-Range 里给出总大小
		NeedSize:           true,
		NameMaxLen:         255,
		ForbiddenChars:     `"*:<>?\|`,
		NoTrailingDotSpace: true,
		MaxFileSize:        250 << 30,
		DirMtime:           true,
	}
}

func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	p, err := provider(cfg)
	if err != nil {
		return nil, err
	}
	r, _, _ := regionOf(cfg)
	finish := func(ctx context.Context, tok *oauthflow.Token) (map[string]any, error) {
		account, err := whoAmI(ctx, deps.HTTPClient, r.Graph, tok.Access)
		if err != nil {
			return nil, err
		}
		res := tok.Fields()
		res["account"] = account
		return res, nil
	}
	if cfg.String("login_mode") == modeCode {
		return oauthflow.NewCodeSession(p, deps.HTTPClient, "打开下面的微软授权页，登录并同意授权。浏览器随后会跳转到一个打不开的 http://localhost 页面，把地址栏里的完整地址复制到这里。", finish), nil
	}
	return oauthflow.NewDeviceSession(ctx, p, deps.HTTPClient, "打开链接，输入下面的代码，用要使用的微软账户登录并同意授权。", finish)
}

// whoAmI 用新令牌读当前用户，确认令牌可用并返回账户名。
func whoAmI(ctx context.Context, hc *http.Client, graph, token string) (string, error) {
	resp, err := oauthflow.Do(ctx, hc, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, graph+"/v1.0/me?$select=userPrincipalName,displayName,mail", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return req, nil
	})
	if err != nil {
		return "", oauthflow.NetError("auth", "Microsoft Graph", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return "", graphErr("auth", "", resp)
	}
	var me struct {
		UPN         string `json:"userPrincipalName"`
		DisplayName string `json:"displayName"`
		Mail        string `json:"mail"`
	}
	if err := oauthflow.ReadJSON(resp, 1<<20, &me); err != nil {
		return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "读取账户信息失败")
	}
	for _, s := range []string{me.UPN, me.Mail, me.DisplayName} {
		if s != "" {
			return s, nil
		}
	}
	return "OneDrive", nil
}

var driveIDRe = regexp.MustCompile(`^[A-Za-z0-9!_\-]{1,256}$`)

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	p, err := provider(cfg)
	if err != nil {
		return nil, err
	}
	tok := oauthflow.TokenFromConfig(cfg)
	if tok.Refresh == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先登录")
	}
	r, _, _ := regionOf(cfg)
	drive := "/me/drive"
	if id := cfg.String("drive_id"); id != "" {
		if !driveIDRe.MatchString(id) {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "Drive ID 格式不正确")
		}
		drive = "/drives/" + id
	}
	root := strings.Trim(strings.ReplaceAll(cfg.String("root_path"), `\`, "/"), "/")
	if root != "" {
		c, err := vfs.CleanPath("/" + root)
		if err != nil {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录「%s」不正确", root)
		}
		root = c
	}
	s := &Storage{
		hc:     deps.HTTPClient,
		src:    oauthflow.NewSource(p, deps.HTTPClient, tok, deps.SaveConfig),
		graph:  r.Graph,
		base:   r.Graph + "/v1.0" + drive,
		root:   root,
		log:    deps.Log,
		shares: newShareRegistry(deps.CacheDir),
		now:    time.Now,
	}
	return s, nil
}
