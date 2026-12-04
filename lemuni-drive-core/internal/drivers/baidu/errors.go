package baidu

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// bdInt 兼容百度接口里有时是数字、有时是字符串的整数字段。
type bdInt int64

func (b *bdInt) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	if s == "" || s == "null" {
		*b = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil {
			return err
		}
		n = int64(f)
	}
	*b = bdInt(n)
	return nil
}

// apiError 是百度接口返回的业务错误。PCS 为 true 表示来自 PCS 接口的 error_code（与网盘接口的 errno 编号空间不同）。
type apiError struct {
	Code int64
	Msg  string
	PCS  bool
}

func (e *apiError) Error() string {
	if s, ok := errnoTexts[e.Code]; ok && !e.PCS {
		return fmt.Sprintf("%s（错误码 %d）", s, e.Code)
	}
	if s, ok := pcsTexts[e.Code]; ok && e.PCS {
		return fmt.Sprintf("%s（错误码 %d）", s, e.Code)
	}
	if e.Msg != "" {
		return fmt.Sprintf("百度网盘返回错误 %d：%s", e.Code, e.Msg)
	}
	return fmt.Sprintf("百度网盘返回错误 %d", e.Code)
}

// 网盘接口（pan.baidu.com/api/*、/rest/2.0/xpan/*）的 errno。
var errnoTexts = map[int64]string{
	-1:    "百度网盘账号权益已过期",
	-3:    "文件不存在",
	-6:    "百度网盘登录已失效，请重新登录",
	-7:    "文件名不合法或没有访问权限",
	-8:    "文件或目录已存在",
	-9:    "文件或目录不存在",
	-10:   "百度网盘空间不足",
	-62:   "百度网盘要求人工验证（风控），请先在官方网页或 App 上完成验证后再试",
	2:     "参数错误",
	4:     "百度网盘拒绝了这次操作",
	6:     "不允许接入用户数据",
	10:    "创建文件失败",
	12:    "批量操作部分失败",
	111:   "有其他异步任务正在执行，请稍后重试",
	9013:  "今日上传次数已达上限",
	20011: "应用审核中，仅限前 10 个用户使用",
	20012: "接口调用次数超限（未审核的开放平台应用每小时只能调用 10 次），请稍后重试或在开放平台提交应用审核",
	20013: "开放平台应用没有这个接口的权限",
	20016: "百度网盘授权已过期，请重新授权",
	20017: "百度网盘授权已失效，请重新授权",
	20020: "路径不在开放平台应用允许访问的范围内",
	31023: "参数错误",
	31024: "没有访问权限",
	31034: "接口调用过于频繁，请稍后重试",
	31045: "百度网盘身份验证失败，请重新登录",
	31061: "文件已存在",
	31062: "文件名不合法",
	31064: "上传路径错误",
	31066: "文件不存在",
	31190: "文件分片校验失败",
	31299: "分片大小不正确",
	31326: "下载被防盗链拦截",
	31355: "上传任务已失效",
	31360: "下载链接已过期",
	31362: "下载链接签名错误",
	31363: "分片缺失",
	31364: "分片超过大小限制",
	31365: "文件超过账号允许的单文件大小",
}

// PCS 接口（d.pcs.baidu.com）的 error_code。
var pcsTexts = map[int64]string{
	110:   "百度网盘授权无效，请重新授权",
	111:   "百度网盘授权已过期，请重新授权",
	31034: "接口调用过于频繁，请稍后重试",
	31045: "百度网盘身份验证失败，请重新登录",
	31064: "上传路径错误",
	31066: "文件不存在",
	31190: "文件分片校验失败",
	31299: "分片大小不正确",
	31355: "上传任务已失效",
	31363: "分片缺失",
	31364: "分片超过大小限制",
}

func (e *apiError) notFound() bool {
	return e.Code == -9 || e.Code == -3 || e.Code == 31066
}

func (e *apiError) authInvalid() bool {
	if e.PCS {
		return e.Code == 110 || e.Code == 111 || e.Code == 31045
	}
	return e.Code == -6 || e.Code == 20016 || e.Code == 20017 || e.Code == 31045
}

func (e *apiError) rateLimited() bool {
	return e.Code == 31034 || (!e.PCS && (e.Code == 20012 || e.Code == 9013 || e.Code == -62))
}

// kind 把业务错误归到 vfs 统一错误。
func (e *apiError) kind() error {
	switch {
	case e.notFound():
		return vfs.ErrNotExist
	case e.authInvalid():
		return vfs.ErrAuthExpired
	case e.rateLimited():
		return vfs.ErrRateLimited
	}
	if e.PCS {
		switch e.Code {
		case 31064:
			return vfs.ErrInvalidPath
		case 31364:
			return vfs.ErrTooLarge
		case 31355, 31363, 31190, 31299:
			return vfs.ErrConflict
		}
		return nil
	}
	switch e.Code {
	case -8, 31061:
		return vfs.ErrExist
	case -10:
		return vfs.ErrQuotaExceeded
	case -7, 31062, 31064:
		return vfs.ErrInvalidPath
	case -1, 4, 6, 20011, 20013, 20020, 31024, 31326:
		return vfs.ErrPermission
	case 31364, 31365:
		return vfs.ErrTooLarge
	case 111:
		return vfs.ErrUnavailable
	case 31355, 31363, 31190, 31299:
		return vfs.ErrConflict
	}
	return nil
}

// wrapErr 把任意底层错误转换成带操作与路径的 vfs 错误。错误里不会出现地址、Cookie 与令牌。
func wrapErr(op, p string, err error) error {
	if err == nil {
		return nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		if ve.Path == "" && p != "" {
			cp := *ve
			cp.Op, cp.Path = op, p
			return &cp
		}
		return err
	}
	var ae *apiError
	if errors.As(err, &ae) {
		k := ae.kind()
		e := &vfs.Error{Op: op, Path: p, Kind: k, Message: ae.Error()}
		if k == vfs.ErrRateLimited {
			e.Retry = time.Minute
		}
		return e
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "连接百度网盘失败：" + netErrText(err)}
}

// netErrText 给出不含 URL 的网络错误说明（url.Error 的文本里有带令牌的完整地址）。
func netErrText(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if err == nil {
		return "未知错误"
	}
	s := err.Error()
	// 兜底：任何看起来像地址的内容都不输出。
	if strings.Contains(s, "://") || strings.Contains(s, "access_token") || strings.Contains(s, "BDUSS") {
		return "网络错误"
	}
	return s
}
