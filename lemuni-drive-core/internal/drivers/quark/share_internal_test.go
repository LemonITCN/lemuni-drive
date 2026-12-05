package quark

import (
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestShareClassify(t *testing.T) {
	logged := &client{v: Quark(), cookie: "__pus=x"}
	anon := &client{v: Quark()}
	cases := []struct {
		c      *client
		save   bool
		status int
		code   int
		msg    string
		want   error
	}{
		{logged, false, 400, 41007, "需要提取码", vfs.ErrSharePassword},
		{logged, false, 400, 41008, "提取码错误", vfs.ErrSharePassword},
		{logged, false, 400, 1, "passcode invalid", vfs.ErrSharePassword},
		{logged, false, 400, 41004, "分享地址已失效", vfs.ErrShareUnavailable},
		{logged, false, 400, 41011, "分享者已取消该分享", vfs.ErrShareUnavailable},
		{logged, false, 400, 41012, "该分享涉及违规内容，已被屏蔽", vfs.ErrShareUnavailable},
		{logged, false, 400, 41006, "分享不存在", vfs.ErrShareUnavailable},
		{logged, false, 400, 1, "share is expired", vfs.ErrShareUnavailable},
		{logged, false, 400, 41019, "访问异常，请完成安全验证", vfs.ErrVerificationRequired},
		{logged, false, 400, 1, "need captcha", vfs.ErrVerificationRequired},
		{logged, false, 400, 1, "请输入验证码后稍后再试", vfs.ErrVerificationRequired},
		{logged, false, 429, 0, "", vfs.ErrRateLimited},
		{logged, false, 400, 1, "操作太频繁", vfs.ErrRateLimited},
		{logged, false, 400, 41010, "stoken 已过期", vfs.ErrShareUnavailable},
		{logged, false, 401, 31001, "require login [guest]", vfs.ErrAuthExpired},
		{anon, false, 401, 31001, "require login [guest]", vfs.ErrNotSupported},
		{logged, true, 400, 32003, "非会员单次转存文件数不能超过 500 个", vfs.ErrQuotaExceeded},
		{logged, true, 400, 1, "容量不足", vfs.ErrQuotaExceeded},
		{logged, true, 400, 1, "capacity limit", vfs.ErrQuotaExceeded},
		{logged, false, 500, 1, "server error", vfs.ErrUnavailable},
	}
	for _, c := range cases {
		err := c.c.shareClassify(c.save)(c.status, c.code, c.msg)
		if !errors.Is(err, c.want) {
			t.Errorf("%q（save=%v）= %v，期望 %v", c.msg, c.save, err, c.want)
		}
	}
	if err := logged.shareClassify(false)(400, 41010, "stoken 已过期"); !errors.Is(err, errStoken) {
		t.Errorf("令牌失效应可识别：%v", err)
	}
	// 转存以外的场景里「超过」不算容量问题
	if err := logged.shareClassify(false)(400, 41008, "提取码错误次数超过限制"); !errors.Is(err, vfs.ErrSharePassword) {
		t.Errorf("提取码错误：%v", err)
	}
}

func TestShareNames(t *testing.T) {
	for in, want := range map[string]string{"a/b": "a／b", " x\x01y ": "xy", "..": "fid", "": "fid", "正常.txt": "正常.txt"} {
		if got := cleanName(in, "fid"); got != want {
			t.Errorf("cleanName(%q) = %q", in, got)
		}
	}
	if dupName("a.txt", 2, false) != "a (2).txt" || dupName("a.txt", 3, true) != "a.txt (3)" || dupName(".env", 2, false) != ".env (2)" || dupName("README", 2, false) != "README (2)" {
		t.Error("dupName")
	}
	if s := encodeFragment([]fragSeg{{fid: "abc", name: "a-b c"}}); !strings.Contains(s, "abc-a*101b%20c") {
		t.Errorf("encodeFragment = %s", s)
	}
}
