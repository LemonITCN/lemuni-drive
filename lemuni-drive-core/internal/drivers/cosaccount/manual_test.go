package cosaccount

import (
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct/acctest"
)

// TestManualConformance 用真实账号手测（scripts/manual/cos_account.sh）：
// LEMUNI_COS_ACCOUNT_CONFIG 是驱动配置 JSON 的路径，LEMUNI_COS_ACCOUNT_BUCKET 是跑一致性测试用的存储桶（可选）。
func TestManualConformance(t *testing.T) {
	acctest.Manual(t, driver{}, "LEMUNI_COS_ACCOUNT_CONFIG", "LEMUNI_COS_ACCOUNT_BUCKET")
}
