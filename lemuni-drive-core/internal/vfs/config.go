package vfs

import (
	"fmt"
	"strconv"
	"strings"
)

// 驱动读取配置的辅助方法。缺失键返回零值；类型不符时尽量转换。

// String 读取字符串（去掉首尾空白）。
func (c Config) String(key string) string {
	switch v := c[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

// Raw 读取未去空白的字符串（密码、私钥等）。
func (c Config) Raw(key string) string {
	if s, ok := c[key].(string); ok {
		return s
	}
	return c.String(key)
}

// Int 读取整数；缺失或无法解析时返回 def。
func (c Config) Int(key string, def int64) int64 {
	switch v := c[key].(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
	}
	return def
}

// Bool 读取布尔值；缺失时返回 def。
func (c Config) Bool(key string, def bool) bool {
	switch v := c[key].(type) {
	case bool:
		return v
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b
		}
	}
	return def
}

// Require 检查必填字段，缺失时返回 ErrInvalidConfig。
func (c Config) Require(keys ...string) error {
	var miss []string
	for _, k := range keys {
		if c.String(k) == "" {
			miss = append(miss, k)
		}
	}
	if len(miss) > 0 {
		return Errorf("config", "", ErrInvalidConfig, "缺少必填项：%s", strings.Join(miss, ", "))
	}
	return nil
}

// Clone 复制配置。
func (c Config) Clone() Config {
	out := make(Config, len(c))
	for k, v := range c {
		out[k] = v
	}
	return out
}
