// Package all 用空白导入把全部存储驱动注册进程序。新增驱动时在这里加一行。
package all

import (
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/aliyundrive"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/azureblob"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/baidu"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/cloud115"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/cos"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/cosaccount"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/dropbox"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/ftp"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/googledrive"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/lemuni"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/local"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/oss"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/ossaccount"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/pan123"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3account"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/sftp"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/smb"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/tianyi"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/uc"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/webdav"
)
