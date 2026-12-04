package uc

// 用真实账号手测（scripts/manual/uc.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。
// UC 网盘没有扫码方式：在配置文件里填好 cookie 后 login 只做校验（也可以直接 test）。

import (
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/manualtest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
)

func TestManualLogin(t *testing.T) {
	manualtest.Login(t, "UC", "uc-qr.png", quark.NewDriver(Variant()))
}

func TestManualConformance(t *testing.T) { manualtest.Conformance(t, "UC", quark.NewDriver(Variant())) }
