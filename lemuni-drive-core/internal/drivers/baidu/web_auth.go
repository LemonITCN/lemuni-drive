package baidu

// 百度账号网页扫码登录（接口行为见 docs/drivers/baidu.md，自行实现）：
//  1. passport /v2/api/getqrcode 取 sign 与二维码图片地址；
//  2. passport /channel/unicast?channel_id=<sign> 长轮询：errno=1 无变化；errno=0 时 channel_v 里
//     status=1 已扫码、status=2 手机上取消（回到等待扫码）、没有 status 且有 v 表示已确认；其他 errno 视为二维码失效；
//  3. passport /v3/login/main/qrbdusslogin?bduss=<v> 换到会话：code=110000 成功，data.session 里有 bduss、ptoken、
//     stokenList（「产品#stoken」列表，取 netdisk 的那个）。最终写进配置的是 Cookie 字符串。

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	qrTTL        = 3 * time.Minute  // 二维码本地有效期（百度侧过期以接口返回为准）
	unicastWait  = 35 * time.Second // 单次长轮询最长等待
	qrPollAfter  = time.Second
	errQRExpired = errors.New("二维码已失效")
)

type qrSession struct {
	hc   *http.Client
	ep   endpoints
	now  func() time.Time
	sign string

	mu     sync.Mutex
	step   vfs.AuthStep
	result map[string]any
}

func ms(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }

func passportGet(ctx context.Context, hc *http.Client, endpoint string, q url.Values) ([]byte, error) {
	resp, err := doHTTP(ctx, hc, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
		if err != nil {
			return nil, errors.New("百度账号服务地址不正确")
		}
		req.Header.Set("User-Agent", webAPIUserAgent)
		req.Header.Set("Referer", "https://pan.baidu.com/")
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	buf, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("百度账号服务返回 HTTP " + strconv.Itoa(resp.StatusCode))
	}
	return buf, nil
}

func startQRAuth(ctx context.Context, deps vfs.Deps, ep endpoints) (vfs.AuthSession, error) {
	s := &qrSession{hc: deps.HTTPClient, ep: ep, now: time.Now}
	q := url.Values{"lp": {"pc"}, "qrloginfrom": {"pc"}, "apiver": {"v3"}, "tpl": {"netdisk"}, "tt": {ms(s.now())}}
	data, err := passportGet(ctx, s.hc, ep.Passport+"/v2/api/getqrcode", q)
	if err != nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "获取登录二维码失败：%s", netErrText(err))
	}
	var r struct {
		Errno  bdInt  `json:"errno"`
		Sign   string `json:"sign"`
		ImgURL string `json:"imgurl"`
	}
	if err := json.Unmarshal(looseJSON(data), &r); err != nil || r.Errno != 0 || r.Sign == "" || r.ImgURL == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "百度没有返回登录二维码")
	}
	img := r.ImgURL
	if !strings.Contains(img, "://") {
		img = "https://" + strings.TrimPrefix(img, "//")
	}
	c := &client{ep: ep}
	if !c.trusted(img) {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "百度返回的二维码地址不可信")
	}
	dataURL, err := fetchImage(ctx, s.hc, img)
	if err != nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "获取登录二维码图片失败")
	}
	s.sign = r.Sign
	s.step = vfs.AuthStep{Kind: "qrcode", QRImage: dataURL, Status: "waiting_scan",
		Message: "请用百度网盘 App 扫码登录", ExpiresAt: s.now().Add(qrTTL), PollAfter: qrPollAfter}
	return s, nil
}

func (s *qrSession) Current() vfs.AuthStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.step
}

func (s *qrSession) Result() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

func (s *qrSession) Close() {}

func (s *qrSession) expire() vfs.AuthStep {
	s.step = vfs.AuthStep{Kind: "expired", Message: "二维码已失效，请刷新后重新扫码"}
	return s.step
}

// Poll 做一次长轮询并推进状态。
func (s *qrSession) Poll(ctx context.Context, _ map[string]string) (vfs.AuthStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.step.Kind {
	case "done", "failed", "expired":
		return s.step, nil
	}
	if s.now().After(s.step.ExpiresAt) {
		return s.expire(), nil
	}
	pctx, cancel := context.WithTimeout(ctx, unicastWait)
	defer cancel()
	q := url.Values{"channel_id": {s.sign}, "tpl": {"netdisk"}, "apiver": {"v3"}, "callback": {"cb"}, "tt": {ms(s.now())}}
	data, err := passportGet(pctx, s.hc, s.ep.Passport+"/channel/unicast", q)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return s.step, nil // 长轮询超时：没有变化
		}
		return s.step, vfs.Errorf("auth", "", vfs.ErrUnavailable, "查询扫码状态失败：%s", netErrText(err))
	}
	ev, err := parseUnicast(data)
	if err != nil {
		if errors.Is(err, errQRExpired) {
			return s.expire(), nil
		}
		return s.step, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s", err.Error())
	}
	switch ev.state {
	case "waiting":
		if ev.cancelled {
			s.step.Status, s.step.Message = "waiting_scan", "已在手机上取消，请重新扫码"
		}
		return s.step, nil
	case "scanned":
		s.step.Status, s.step.Message = "scanned", "已扫码，请在手机上确认登录"
		return s.step, nil
	}
	// 已确认：换会话。
	sess, err := s.login(ctx, ev.v)
	if err != nil {
		s.step = vfs.AuthStep{Kind: "failed", Message: err.Error()}
		return s.step, nil
	}
	s.result = sess
	s.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
	return s.step, nil
}

type unicastEvent struct {
	state     string // waiting / scanned / confirmed
	cancelled bool
	v         string
}

// parseUnicast 解析长轮询结果（JSONP 包裹，channel_v 是字符串化的 JSON）。
func parseUnicast(data []byte) (unicastEvent, error) {
	var r struct {
		Errno    bdInt  `json:"errno"`
		ChannelV string `json:"channel_v"`
	}
	if err := json.Unmarshal(looseJSON(data), &r); err != nil {
		return unicastEvent{}, errors.New("百度返回的扫码状态无法识别")
	}
	switch r.Errno {
	case 0:
	case 1:
		return unicastEvent{state: "waiting"}, nil
	default:
		return unicastEvent{}, errQRExpired
	}
	var v struct {
		Status *bdInt `json:"status"`
		V      string `json:"v"`
	}
	if err := json.Unmarshal(looseJSON([]byte(r.ChannelV)), &v); err != nil {
		return unicastEvent{}, errors.New("百度返回的扫码状态无法识别")
	}
	if v.Status != nil && *v.Status != 0 {
		switch *v.Status {
		case 1:
			return unicastEvent{state: "scanned"}, nil
		case 2:
			return unicastEvent{state: "waiting", cancelled: true}, nil
		}
		return unicastEvent{state: "waiting"}, nil
	}
	if v.V == "" {
		return unicastEvent{}, errors.New("百度返回的扫码状态缺少登录凭证")
	}
	return unicastEvent{state: "confirmed", v: v.V}, nil
}

// login 用扫码确认得到的临时凭证换登录会话，返回要写进配置的字段。
func (s *qrSession) login(ctx context.Context, v string) (map[string]any, error) {
	now := s.now()
	q := url.Values{"v": {ms(now)}, "bduss": {v}, "u": {"https://pan.baidu.com/disk/home"}, "loginVersion": {"v4"},
		"qrcode": {"1"}, "tpl": {"netdisk"}, "apiver": {"v3"}, "tt": {ms(now)}, "time": {strconv.FormatInt(now.Unix(), 10)}}
	data, err := passportGet(ctx, s.hc, s.ep.Passport+"/v3/login/main/qrbdusslogin", q)
	if err != nil {
		return nil, errors.New("登录百度账号失败：" + netErrText(err))
	}
	var r struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Session struct {
				Bduss      string `json:"bduss"`
				Ptoken     string `json:"ptoken"`
				Stoken     string `json:"stoken"`
				StokenList string `json:"stokenList"`
			} `json:"session"`
			User struct {
				Username    string `json:"username"`
				DisplayName string `json:"displayName"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(looseJSON(data), &r); err != nil {
		return nil, errors.New("百度返回的登录结果无法识别")
	}
	if r.Code != "110000" || r.Data.Session.Bduss == "" {
		return nil, errors.New("百度账号登录失败，请重新扫码")
	}
	parts := []string{"BDUSS=" + r.Data.Session.Bduss}
	if st := netdiskStoken(r.Data.Session.StokenList); st != "" {
		parts = append(parts, "STOKEN="+st)
	}
	if r.Data.Session.Ptoken != "" {
		parts = append(parts, "PTOKEN="+r.Data.Session.Ptoken)
	}
	cookie := strings.Join(parts, "; ")
	// 账号名以网盘接口（gettemplatevariable）返回的为准，与网页登录、粘贴 Cookie 两种方式一致；
	// 扫码登录接口的 user.username 对部分账号（手机号注册、未设用户名）是空的（2026-12-04 用户实测扫码后账号为空）。
	// 这一步同时确认 Cookie 对网盘有效；网络错误时不阻断登录，退回扫码接口给的名字。
	name, err := verifyCookie(ctx, s.hc, s.ep, cookie)
	if err != nil {
		if errors.Is(err, vfs.ErrAuthExpired) {
			return nil, errors.New("百度网盘没有接受这次登录，请重新扫码")
		}
		name = ""
	}
	if name == "" {
		name = r.Data.User.Username
	}
	if name == "" {
		name = r.Data.User.DisplayName
	}
	return map[string]any{"login_mode": modeWeb, "cookie": cookie, "username": name}, nil
}

// netdiskStoken 从 stokenList（HTML 转义后的 JSON 数组，元素形如「netdisk#xxxx」）里取网盘的 STOKEN。
func netdiskStoken(list string) string {
	if list == "" {
		return ""
	}
	var items []string
	if err := json.Unmarshal([]byte(html.UnescapeString(list)), &items); err != nil {
		return ""
	}
	for _, it := range items {
		if k, v, ok := strings.Cut(it, "#"); ok && k == "netdisk" {
			return v
		}
	}
	return ""
}

// looseJSON 把百度账号接口返回的「宽松 JSON」（JSONP 包裹、单引号字符串、\& 之类的非法转义）整理成标准 JSON。
func looseJSON(data []byte) []byte {
	s := string(data)
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return data
	}
	s = s[i : j+1]
	var b strings.Builder
	b.Grow(len(s))
	inStr := false
	var quote byte
	for k := 0; k < len(s); k++ {
		ch := s[k]
		if !inStr {
			if ch == '"' || ch == '\'' {
				inStr, quote = true, ch
				b.WriteByte('"')
				continue
			}
			b.WriteByte(ch)
			continue
		}
		switch {
		case ch == '\\' && k+1 < len(s):
			nx := s[k+1]
			k++
			switch nx {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't', 'u':
				b.WriteByte('\\')
				b.WriteByte(nx)
			case '\'':
				b.WriteByte('\'')
			default:
				b.WriteByte(nx) // 非法转义（如 \&）去掉反斜杠
			}
		case ch == quote:
			inStr = false
			b.WriteByte('"')
		case ch == '"': // 单引号字符串里的双引号
			b.WriteString(`\"`)
		case ch < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte("0123456789abcdef"[ch>>4])
			b.WriteByte("0123456789abcdef"[ch&15])
		default:
			b.WriteByte(ch)
		}
	}
	return []byte(b.String())
}
