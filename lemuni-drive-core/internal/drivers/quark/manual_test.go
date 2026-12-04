package quark_test

// 用真实账号手测（scripts/manual/quark.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/manualtest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
)

func TestManualLogin(t *testing.T) {
	manualtest.Login(t, "QUARK", "quark-qr.png", quark.NewDriver(quark.Quark()))
}

func TestManualConformance(t *testing.T) {
	manualtest.Conformance(t, "QUARK", quark.NewDriver(quark.Quark()))
}
