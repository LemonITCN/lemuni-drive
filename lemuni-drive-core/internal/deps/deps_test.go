package deps

// 测试用依赖（S3 一致性测试的内存服务端）。
import (
	_ "github.com/johannesboyne/gofakes3"
	_ "github.com/johannesboyne/gofakes3/backend/s3mem"
)
