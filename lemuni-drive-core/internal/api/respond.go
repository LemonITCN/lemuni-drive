package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
)

// MaxJSONBody 是 JSON 请求体默认上限（spec §12.2）。
const MaxJSONBody = 2 << 20

// MaxPageLimit 是列表与搜索接口单页上限（spec §12.2）。
const MaxPageLimit = 1000

// writeJSON 写 JSON 响应（禁止缓存）。
func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

// ok 写 200 JSON。
func ok(w http.ResponseWriter, v any) { writeJSON(w, http.StatusOK, v) }

// noContent 写 204。
func noContent(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// page 是分页结果。
type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func items[T any](xs []T, next string) page[T] {
	if xs == nil {
		xs = []T{}
	}
	return page[T]{Items: xs, NextCursor: next}
}

// decode 解析 JSON 请求体（上限 MaxJSONBody，拒绝未知字段之外的多余内容）。空请求体视为 {}。
func decode(r *http.Request, dst any) error {
	body := http.MaxBytesReader(nil, r.Body, MaxJSONBody)
	b, err := io.ReadAll(body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return apierr.New(apierr.CodeTooLarge, "请求体过大")
		}
		return apierr.BadRequest("读取请求体失败")
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		b = []byte("{}")
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return apierr.Newf(apierr.CodeBadRequest, "请求体不是合法的 JSON：%s", jsonErrMsg(err))
	}
	return nil
}

// jsonErrMsg 给出不含输入内容的 JSON 错误说明。
func jsonErrMsg(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		if te.Field != "" {
			return "字段 " + te.Field + " 的类型不正确"
		}
		return "字段类型不正确"
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return "语法错误"
	}
	msg := err.Error()
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return msg
}

// qInt 读取整数查询参数；缺失返回 def，格式错误返回参数错误。
func qInt(r *http.Request, key string, def int64) (int64, error) {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, apierr.Newf(apierr.CodeBadRequest, "参数 %s 必须是整数", key)
	}
	return n, nil
}

// qLimit 读取 limit（默认 def，上限 MaxPageLimit）。
func qLimit(r *http.Request, def int) (int, error) {
	n, err := qInt(r, "limit", int64(def))
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		n = int64(def)
	}
	if n > MaxPageLimit {
		n = MaxPageLimit
	}
	return int(n), nil
}

// qBool 读取布尔查询参数（1/true/yes 为真）。
func qBool(r *http.Request, key string) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// qTime 读取 RFC 3339 时间参数。
func qTime(r *http.Request, key string) (*time.Time, error) {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, apierr.Newf(apierr.CodeBadRequest, "参数 %s 必须是 RFC 3339 时间", key)
	}
	return &t, nil
}

// qPath 读取必填的 path 参数。
func qPath(r *http.Request) (string, error) {
	p := r.URL.Query().Get("path")
	if p == "" {
		return "", apierr.New(apierr.CodeBadRequest, "缺少参数 path")
	}
	return p, nil
}

// urlParam 读取路由参数并做百分号解码（chi 在请求带 RawPath 时返回未解码的段）。
func urlParam(r *http.Request, key string) string {
	v := chi.URLParam(r, key)
	if u, err := url.PathUnescape(v); err == nil {
		return u
	}
	return v
}

// pathID 读取路由里的整数 ID。
func pathID(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, apierr.New(apierr.CodeNotFound, "")
	}
	return n, nil
}
