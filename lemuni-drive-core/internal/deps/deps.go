//go:build tools

// Package deps 固定内核会用到的第三方依赖，避免并行开发时 go mod tidy 把还没被引用的依赖删掉。
// 全部模块接入后可以删除本文件。
package deps

import (
	_ "github.com/go-chi/chi/v5"
	_ "github.com/gofrs/flock"
	_ "github.com/kardianos/service"
	_ "github.com/minio/minio-go/v7"
	_ "github.com/modelcontextprotocol/go-sdk/mcp"
	_ "github.com/oklog/ulid/v2"
	_ "github.com/pelletier/go-toml/v2"
	_ "github.com/pkg/sftp"
	_ "github.com/robfig/cron/v3"
	_ "github.com/studio-b12/gowebdav"
	_ "github.com/willscott/go-nfs"
	_ "golang.org/x/crypto/ssh"
	_ "golang.org/x/net/webdav"
	_ "golang.org/x/term"
	_ "modernc.org/sqlite"
	_ "rsc.io/qr"
)
