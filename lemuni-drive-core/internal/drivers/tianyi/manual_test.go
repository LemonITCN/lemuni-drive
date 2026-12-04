package tianyi

// 用真实账号手测（scripts/manual/tianyi.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/manualtest"
)

func TestManualLogin(t *testing.T) { manualtest.Login(t, "TIANYI", "tianyi-qr.png", driver{}) }

func TestManualConformance(t *testing.T) { manualtest.Conformance(t, "TIANYI", driver{}) }
