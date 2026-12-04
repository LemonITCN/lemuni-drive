package api

// 交互授权里与内嵌登录页（AuthStep.Kind=webview）相关的接口层细节（docs/drivers.md §3.2）：
//   - 客户端能力：请求头 X-Lemuni-Client-Caps（或查询参数 client_caps）声明 webview 时，
//     引擎才允许开始需要内嵌浏览器的登录方式；远程服务器管理代理会原样转发这个请求头；
//   - /login/poll 的 inputs：值可以是字符串，也可以直接是 JSON（如 webview_cookies 的数组），
//     非字符串的值转成紧凑的 JSON 文本交给驱动。

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// clientCtx 返回带客户端能力的请求上下文。
func clientCtx(r *http.Request) context.Context {
	raw := r.Header.Get(vfs.ClientCapsHeader)
	if raw == "" {
		raw = r.URL.Query().Get("client_caps")
	}
	return vfs.WithClientCaps(r.Context(), vfs.ParseClientCaps(raw))
}

// authInputs 是 /login/poll 的 inputs：接受字符串值，也接受任意 JSON 值（转成 JSON 文本）。
type authInputs map[string]string

func (a *authInputs) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := authInputs{}
	for k, v := range raw {
		v = bytes.TrimSpace(v)
		if len(v) == 0 || string(v) == "null" {
			continue
		}
		if v[0] == '"' {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return err
			}
			out[k] = s
			continue
		}
		var buf bytes.Buffer
		if err := json.Compact(&buf, v); err != nil {
			return err
		}
		out[k] = buf.String()
	}
	*a = out
	return nil
}
