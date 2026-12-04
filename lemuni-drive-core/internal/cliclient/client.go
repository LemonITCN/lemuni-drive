// Package cliclient 是命令行、交互式菜单共用的守护进程客户端：经本机控制通道（internal/localctl）调用
// spec §15 的 HTTP 接口。所有入口都只走同一套接口（spec §3），这里不直接碰数据库。
package cliclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
)

// ErrNotRunning 表示守护进程没有运行（退出码 3）。
var ErrNotRunning = localctl.ErrNotRunning

// Client 是守护进程客户端。
type Client struct {
	// Dir 是数据目录（测试客户端为零值）。
	Dir datadir.Dir
	// HC 发请求的 HTTP 客户端。
	HC *http.Client
	// Base 是接口根地址（不含 /api/v1）。
	Base string
}

// New 返回经本机控制通道连接数据目录 dir 的客户端。
func New(dir datadir.Dir) *Client {
	return &Client{Dir: dir, HC: localctl.HTTPClient(dir), Base: localctl.BaseURL}
}

// NewHTTP 返回连接任意 HTTP 地址的客户端（测试用）。
func NewHTTP(hc *http.Client, base string) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{HC: hc, Base: strings.TrimRight(base, "/")}
}

// URL 拼出接口地址：p 为 /api/v1 之后的部分（以 / 开头），q 为查询参数（可为 nil）。
func (c *Client) URL(p string, q url.Values) string {
	u := c.Base + "/api/v1" + p
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// Call 发 JSON 请求：body 为 nil 时不带请求体；out 为 nil 时丢弃响应体。
// 接口返回错误时得到 *apierr.Error；守护进程没运行时得到 ErrNotRunning。
func (c *Client) Call(ctx context.Context, method, p string, q url.Values, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	h := http.Header{}
	if body != nil {
		h.Set("Content-Type", "application/json")
	}
	h.Set("Accept", "application/json")
	resp, err := c.Do(ctx, method, p, q, rd, h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("守护进程返回的内容无法解析：%w", err)
	}
	return nil
}

// Do 发原始请求，状态码 >= 400 时解析为错误并关闭响应体。成功时调用方负责关闭 resp.Body。
func (c *Client) Do(ctx context.Context, method, p string, q url.Values, body io.Reader, h http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.URL(p, q), body)
	if err != nil {
		return nil, err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	resp, err := c.HC.Do(req)
	if err != nil {
		if errors.Is(err, localctl.ErrNotRunning) {
			return nil, ErrNotRunning
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		return nil, DecodeError(resp)
	}
	return resp, nil
}

// DecodeError 把错误响应解析成 *apierr.Error。
func DecodeError(resp *http.Response) error {
	var body struct {
		Error *apierr.Error `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if json.Unmarshal(b, &body) == nil && body.Error != nil && body.Error.Code != "" {
		e := apierr.New(body.Error.Code, body.Error.Message)
		for k, v := range body.Error.Detail {
			e = e.WithDetail(k, v)
		}
		return e
	}
	return fmt.Errorf("守护进程返回 %s", resp.Status)
}

// ExitCode 把错误换成退出码（spec §5：1 一般错误；2 参数错误；3 守护进程未运行；4 权限不足；5 未找到）。
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, ErrNotRunning) {
		return 3
	}
	return apierr.ExitCode(err)
}

// IsCode 判断错误是否为某个接口错误码。
func IsCode(err error, code string) bool {
	var ae *apierr.Error
	return errors.As(err, &ae) && ae.Code == code
}

// Message 返回给人看的错误说明。
func Message(err error) string {
	if errors.Is(err, ErrNotRunning) {
		return "守护进程没有运行（lemuni-drive daemon --detach 在后台启动）"
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		if ae.Message == "" {
			return ae.Code
		}
		return ae.Message
	}
	return err.Error()
}

// Event 是事件流里的一条事件（spec §15.3）。
type Event struct {
	Type string
	Data json.RawMessage
}

// Events 订阅事件流，ctx 结束或连接断开时关闭通道。
func (c *Client) Events(ctx context.Context) (<-chan Event, error) {
	resp, err := c.Do(ctx, http.MethodGet, "/events", nil, nil, http.Header{"Accept": {"text/event-stream"}})
	if err != nil {
		return nil, err
	}
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		var typ string
		var data strings.Builder
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if typ != "" {
					select {
					case ch <- Event{Type: typ, Data: json.RawMessage(data.String())}:
					case <-ctx.Done():
						return
					}
				}
				typ = ""
				data.Reset()
			case strings.HasPrefix(line, "event:"):
				typ = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			}
		}
	}()
	return ch, nil
}
