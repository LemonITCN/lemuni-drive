// Package config 读取启动配置（spec §4.2）。优先级：命令行参数 > 环境变量（含 <变量>_FILE）> <数据目录>/lemuni-drive.toml > 默认值。
//
// 数据目录本身只来自命令行或 LEMUNI_DATA_DIR（配置文件就在数据目录里）。
// 主密钥、初始管理员账号口令只来自环境变量（或 _FILE），不读配置文件，避免口令落进容易被复制的文本里。
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

// 默认值。
const (
	DefaultListen       = "127.0.0.1:7800"
	DefaultDockerListen = "0.0.0.0:7800"
	DefaultCacheMax     = int64(20) << 30 // 20 GiB
	DefaultLogLevel     = "info"
)

// Server 是 Web 端配置（spec §10）。
type Server struct {
	// Enabled 启动时打开 Web 端（nil 表示配置里没写，以数据库里的开关状态为准）。
	Enabled        *bool    `toml:"enabled"`
	Listen         string   `toml:"listen"`
	PublicURL      string   `toml:"public_url"`
	TrustedProxies []string `toml:"trusted_proxies"`
	AllowPlainHTTP bool     `toml:"allow_plain_http"`
	// PlainHTTPPrivateOnly Web 端走明文 HTTP 时只接受私有网段来源（spec §10.2，默认开启）。nil 表示默认。
	PlainHTTPPrivateOnly *bool `toml:"plain_http_private_only"`
}

// Cache 是挂载缓存配置（spec §9.3）。
type Cache struct {
	Dir string `toml:"dir"`
	// MaxSize 写法如 "20GiB"、"500MB"、"1073741824"。
	MaxSize string `toml:"max_size"`
}

// Config 是全部启动配置。
type Config struct {
	DataDir string `toml:"-"`

	Server   Server `toml:"server"`
	Cache    Cache  `toml:"cache"`
	Timezone string `toml:"timezone"`
	Log      struct {
		Level string `toml:"level"`
	} `toml:"log"`
	Update struct {
		Check *bool `toml:"check"`
	} `toml:"update"`

	// 以下只来自环境变量（或 _FILE），不写进 toml，也不应打印。
	MasterKey     string `toml:"-"`
	AdminUsername string `toml:"-"`
	AdminPassword string `toml:"-"`

	// 解析后的值（Load 填写）。
	CacheMaxBytes   int64          `toml:"-"`
	TrustedPrefixes []netip.Prefix `toml:"-"`
	Location        *time.Location `toml:"-"`
	InDocker        bool           `toml:"-"`
}

// Flags 是命令行参数；nil 表示命令行没有指定。
type Flags struct {
	DataDir              *string
	ServerEnabled        *bool
	Listen               *string
	PublicURL            *string
	TrustedProxies       *string // 逗号分隔
	AllowPlainHTTP       *bool
	PlainHTTPPrivateOnly *bool
	CacheDir             *string
	CacheMaxSize         *string
	LogLevel             *string
	UpdateCheck          *bool
	Timezone             *string
}

// Env 是环境变量读取函数（测试时可以替换）。
type Env func(key string) (string, bool)

// OSEnv 读取进程环境变量。
func OSEnv(key string) (string, bool) { return os.LookupEnv(key) }

// lookup 读取环境变量；未设置时读 <key>_FILE 指向的文件（去掉末尾换行）。
func lookup(env Env, key string) (string, bool, error) {
	if v, ok := env(key); ok && v != "" {
		return v, true, nil
	}
	if p, ok := env(key + "_FILE"); ok && strings.TrimSpace(p) != "" {
		b, err := os.ReadFile(strings.TrimSpace(p))
		if err != nil {
			return "", false, fmt.Errorf("读取 %s_FILE 指定的文件失败：%w", key, err)
		}
		return strings.TrimRight(string(b), "\r\n"), true, nil
	}
	return "", false, nil
}

// Load 按优先级合并配置并校验。env 为 nil 时读进程环境变量。
func Load(flags Flags, env Env) (*Config, error) {
	if env == nil {
		env = OSEnv
	}
	c := &Config{InDocker: datadir.InDocker()}

	// 数据目录：命令行 > 环境变量 > 默认
	dd := ""
	if flags.DataDir != nil && *flags.DataDir != "" {
		dd = *flags.DataDir
	} else if v, ok, err := lookup(env, "LEMUNI_DATA_DIR"); err != nil {
		return nil, err
	} else if ok {
		dd = strings.TrimSpace(v)
	}
	dir, err := datadir.New(dd)
	if err != nil {
		return nil, err
	}
	c.DataDir = dir.Root

	// 配置文件
	if b, err := os.ReadFile(dir.ConfigPath()); err == nil {
		dec := toml.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(c); err != nil {
			return nil, fmt.Errorf("配置文件 %s 格式错误：%w", dir.ConfigPath(), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取配置文件失败：%w", err)
	}

	// 环境变量
	var firstErr error
	str := func(key string, dst *string, trim bool) {
		v, ok, err := lookup(env, key)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if ok {
			if trim {
				v = strings.TrimSpace(v)
			}
			*dst = v
		}
	}
	boolean := func(key string, dst **bool) {
		v, ok, err := lookup(env, key)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if ok {
			b, perr := strconv.ParseBool(strings.TrimSpace(v))
			if perr != nil && firstErr == nil {
				firstErr = fmt.Errorf("环境变量 %s 必须是 true 或 false", key)
			}
			*dst = &b
		}
	}
	var proxies string
	proxiesSet := false
	var plain *bool
	str("LEMUNI_LISTEN", &c.Server.Listen, true)
	str("LEMUNI_PUBLIC_URL", &c.Server.PublicURL, true)
	if v, ok, err := lookup(env, "LEMUNI_TRUSTED_PROXIES"); err != nil {
		return nil, err
	} else if ok {
		proxies, proxiesSet = v, true
	}
	boolean("LEMUNI_SERVER_ENABLED", &c.Server.Enabled)
	boolean("LEMUNI_ALLOW_PLAIN_HTTP", &plain)
	boolean("LEMUNI_PLAIN_HTTP_PRIVATE_ONLY", &c.Server.PlainHTTPPrivateOnly)
	str("LEMUNI_CACHE_DIR", &c.Cache.Dir, true)
	str("LEMUNI_CACHE_MAX_SIZE", &c.Cache.MaxSize, true)
	str("LEMUNI_LOG_LEVEL", &c.Log.Level, true)
	boolean("LEMUNI_UPDATE_CHECK", &c.Update.Check)
	str("LEMUNI_TZ", &c.Timezone, true)
	str("LEMUNI_MASTER_KEY", &c.MasterKey, true)
	str("LEMUNI_ADMIN_USERNAME", &c.AdminUsername, true)
	str("LEMUNI_ADMIN_PASSWORD", &c.AdminPassword, false) // 口令不去空白
	if firstErr != nil {
		return nil, firstErr
	}
	if plain != nil {
		c.Server.AllowPlainHTTP = *plain
	}

	// 命令行
	if f := flags.ServerEnabled; f != nil {
		c.Server.Enabled = f
	}
	if f := flags.Listen; f != nil {
		c.Server.Listen = strings.TrimSpace(*f)
	}
	if f := flags.PublicURL; f != nil {
		c.Server.PublicURL = strings.TrimSpace(*f)
	}
	if f := flags.TrustedProxies; f != nil {
		proxies, proxiesSet = *f, true
	}
	if f := flags.AllowPlainHTTP; f != nil {
		c.Server.AllowPlainHTTP = *f
	}
	if f := flags.PlainHTTPPrivateOnly; f != nil {
		c.Server.PlainHTTPPrivateOnly = f
	}
	if f := flags.CacheDir; f != nil {
		c.Cache.Dir = strings.TrimSpace(*f)
	}
	if f := flags.CacheMaxSize; f != nil {
		c.Cache.MaxSize = strings.TrimSpace(*f)
	}
	if f := flags.LogLevel; f != nil {
		c.Log.Level = strings.TrimSpace(*f)
	}
	if f := flags.UpdateCheck; f != nil {
		c.Update.Check = f
	}
	if f := flags.Timezone; f != nil {
		c.Timezone = strings.TrimSpace(*f)
	}
	if proxiesSet {
		c.Server.TrustedProxies = nil
		for _, p := range strings.Split(proxies, ",") {
			if p = strings.TrimSpace(p); p != "" {
				c.Server.TrustedProxies = append(c.Server.TrustedProxies, p)
			}
		}
	}

	if err := c.finish(); err != nil {
		return nil, err
	}
	return c, nil
}

// finish 填默认值并校验。
func (c *Config) finish() error {
	if c.Server.Listen == "" {
		if c.InDocker {
			c.Server.Listen = DefaultDockerListen
		} else {
			c.Server.Listen = DefaultListen
		}
	}
	if _, port, err := net.SplitHostPort(c.Server.Listen); err != nil {
		return fmt.Errorf("监听地址 %q 格式不正确，应为 主机:端口", c.Server.Listen)
	} else if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("监听地址 %q 的端口不正确", c.Server.Listen)
	}

	c.Server.PublicURL = strings.TrimRight(c.Server.PublicURL, "/")
	if c.Server.PublicURL != "" {
		u, err := url.Parse(c.Server.PublicURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("对外地址（public_url）必须是 https:// 开头的完整地址，不能带用户名、查询参数")
		}
	}

	c.TrustedPrefixes = nil
	for _, p := range c.Server.TrustedProxies {
		pf, err := ParsePrefix(p)
		if err != nil {
			return fmt.Errorf("反向代理地址 %q 不正确：应为 IP 或网段（如 10.0.0.0/8）", p)
		}
		c.TrustedPrefixes = append(c.TrustedPrefixes, pf)
	}

	if c.Cache.Dir == "" {
		c.Cache.Dir = filepath.Join(c.DataDir, datadir.CacheDir)
	} else if a, err := filepath.Abs(c.Cache.Dir); err == nil {
		c.Cache.Dir = a
	}
	if c.Cache.MaxSize == "" {
		c.CacheMaxBytes = DefaultCacheMax
	} else {
		n, err := ParseSize(c.Cache.MaxSize)
		if err != nil {
			return fmt.Errorf("缓存上限 %q 不正确：%v", c.Cache.MaxSize, err)
		}
		c.CacheMaxBytes = n
	}

	if c.Log.Level == "" {
		c.Log.Level = DefaultLogLevel
	}
	c.Log.Level = strings.ToLower(c.Log.Level)
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("日志级别只能是 debug、info、warn、error")
	}

	if c.Timezone == "" {
		c.Location = time.Local
	} else {
		loc, err := time.LoadLocation(c.Timezone)
		if err != nil {
			return fmt.Errorf("时区 %q 不正确", c.Timezone)
		}
		c.Location = loc
	}
	if c.AdminUsername != "" && c.AdminPassword == "" || c.AdminUsername == "" && c.AdminPassword != "" {
		return errors.New("LEMUNI_ADMIN_USERNAME 与 LEMUNI_ADMIN_PASSWORD 必须同时设置")
	}
	return nil
}

// ParsePrefix 解析 IP 或网段。单个 IP 视为 /32（IPv6 /128）。
func ParsePrefix(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// ParseSize 解析大小：纯数字为字节；支持 K/KB/KiB、M/MB/MiB、G/GB/GiB、T/TB/TiB（一律按 1024 进位）。
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("为空")
	}
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	num, unit := s[:i], strings.ToUpper(strings.TrimSpace(s[i:]))
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 {
		return 0, errors.New("数字不正确")
	}
	mul := float64(1)
	switch strings.TrimSuffix(strings.TrimSuffix(unit, "B"), "I") {
	case "":
	case "K":
		mul = 1 << 10
	case "M":
		mul = 1 << 20
	case "G":
		mul = 1 << 30
	case "T":
		mul = 1 << 40
	default:
		return 0, fmt.Errorf("不认识的单位 %q", unit)
	}
	v := f * mul
	if v > 1<<62 {
		return 0, errors.New("数值过大")
	}
	return int64(v), nil
}

// UpdateCheck 是否每天检查新版本（默认是）。
func (c *Config) UpdateCheck() bool { return c.Update.Check == nil || *c.Update.Check }

// PlainHTTPPrivateOnly Web 端走明文 HTTP 时是否只接受私有网段来源（默认是）。
func (c *Config) PlainHTTPPrivateOnly() bool {
	return c.Server.PlainHTTPPrivateOnly == nil || *c.Server.PlainHTTPPrivateOnly
}

// Dir 返回数据目录。
func (c *Config) Dir() datadir.Dir { return datadir.Dir{Root: c.DataDir} }

// IsTrustedProxy 判断对端地址是否是受信任的反向代理。
func (c *Config) IsTrustedProxy(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range c.TrustedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ListenIsLoopback 判断监听地址是否只在回环上。
func (c *Config) ListenIsLoopback() bool {
	host, _, err := net.SplitHostPort(c.Server.Listen)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Unmap().IsLoopback()
}

// CheckExposure 按 spec §10.2 检查能否以当前监听地址打开 Web 端：
// 监听非回环地址时，必须配置了受信任的反向代理，或显式允许明文 HTTP。
func (c *Config) CheckExposure() error {
	if c.ListenIsLoopback() {
		return nil
	}
	if len(c.TrustedPrefixes) > 0 || c.Server.AllowPlainHTTP {
		return nil
	}
	return fmt.Errorf("监听地址 %s 不是回环地址：请在前面放 HTTPS 反向代理并配置 trusted_proxies（LEMUNI_TRUSTED_PROXIES），"+
		"或显式打开 allow_plain_http（强烈不建议，明文传输口令与文件）", c.Server.Listen)
}
