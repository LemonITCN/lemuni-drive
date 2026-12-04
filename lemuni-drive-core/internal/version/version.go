// Package version 保存构建时注入的版本信息：
//
//	go build -ldflags "-X github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version.Version=0.1.0 ..."
package version

// 构建时注入。
var (
	Version = "0.0.0-dev"
	Commit  = ""
	Date    = ""
)

// Product 是产品名。
const Product = "LemuniDrive"
