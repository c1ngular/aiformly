// Package config 加载并校验 config/app.yaml 应用配置。
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	App           AppConfig           `yaml:"app"`
	Server        ServerConfig        `yaml:"server"`
	TLS           TLSConfig           `yaml:"tls"`
	HTTPRedirect  HTTPRedirectConfig  `yaml:"http_redirect"`
	Database      DatabaseConfig      `yaml:"database"`
	Security      SecurityConfig      `yaml:"security"`
	Authorization AuthorizationConfig `yaml:"authorization"`
	Audit         AuditConfig         `yaml:"audit"`
	Logging       LoggingConfig       `yaml:"logging"`
	Backup        BackupConfig        `yaml:"backup"`
	Limits        LimitsConfig        `yaml:"limits"`
}

// AppConfig 应用级展示配置（系统名称、公司名称等）。
type AppConfig struct {
	// Name 系统名称：登录页/logo/浏览器标题展示；缺省「舆情值班登记管理系统」。
	Name string `yaml:"name"`
	// Company 公司/组织名称：页脚版权信息展示；留空则只显示通用版权文案。
	Company string `yaml:"company"`
}

// AppDefaultName 系统名称缺省值（app.yaml 未配置 app.name 时生效）。
const AppDefaultName = "舆情值班登记管理系统"

// AppName 返回系统名称（空值回退缺省）。
func (c *Config) AppName() string {
	if c.App.Name == "" {
		return AppDefaultName
	}
	return c.App.Name
}

// AppCompany 返回公司/组织名称（已去除首尾空白；可为空）。
func (c *Config) AppCompany() string {
	return strings.TrimSpace(c.App.Company)
}

type ServerConfig struct {
	Host              string        `yaml:"host"`
	Port              int           `yaml:"port"`
	ReadTimeout       time.Duration `yaml:"read_timeout"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
	MaxHeaderBytes    int           `yaml:"max_header_bytes"`
	ShutdownTimeout   time.Duration `yaml:"shutdown_timeout"`
}

type TLSConfig struct {
	Enabled    bool   `yaml:"enabled"`
	CertFile   string `yaml:"cert_file"`
	KeyFile    string `yaml:"key_file"`
	MinVersion string `yaml:"min_version"`
}

type HTTPRedirectConfig struct {
	Enabled    bool `yaml:"enabled"`
	Port       int  `yaml:"port"`
	StatusCode int  `yaml:"status_code"`
}

type DatabaseConfig struct {
	Driver      string        `yaml:"driver"`
	Path        string        `yaml:"path"`
	BusyTimeout time.Duration `yaml:"busy_timeout"`
	JournalMode string        `yaml:"journal_mode"`
	ForeignKeys bool          `yaml:"foreign_keys"`
}

type SecurityConfig struct {
	Password     PasswordConfig     `yaml:"password"`
	PasswordHash PasswordHashConfig `yaml:"password_hash"`
	Login        LoginConfig        `yaml:"login"`
	Session      SessionConfig      `yaml:"session"`
	CSRF         CSRFConfig         `yaml:"csrf"`
	Headers      HeadersConfig      `yaml:"headers"`
	Upload       UploadConfig       `yaml:"upload"`
	Encryption   EncryptionConfig   `yaml:"encryption"`
}

type PasswordConfig struct {
	MinLength int `yaml:"min_length"`
}

type PasswordHashConfig struct {
	Algorithm   string `yaml:"algorithm"`
	MemoryKiB   uint32 `yaml:"memory_kib"`
	Iterations  uint32 `yaml:"iterations"`
	Parallelism uint8  `yaml:"parallelism"`
	SaltLength  uint32 `yaml:"salt_length"`
	KeyLength   uint32 `yaml:"key_length"`
}

type LoginConfig struct {
	MaxAttempts     int           `yaml:"max_attempts"`
	LockDuration    time.Duration `yaml:"lock_duration"`
	RateLimit       int           `yaml:"rate_limit"`
	RateLimitWindow time.Duration `yaml:"rate_limit_window"`
}

type SessionConfig struct {
	Timeout         time.Duration `yaml:"timeout"`
	AbsoluteTimeout time.Duration `yaml:"absolute_timeout"`
	CookieName      string        `yaml:"cookie_name"`
	CookieSecure    bool          `yaml:"cookie_secure"`
	CookieHTTPOnly  bool          `yaml:"cookie_http_only"`
	CookieSameSite  string        `yaml:"cookie_same_site"`
}

type CSRFConfig struct {
	Enabled bool `yaml:"enabled"`
}

type HeadersConfig struct {
	HSTSEnabled        bool   `yaml:"hsts_enabled"`
	HSTSMaxAge         int    `yaml:"hsts_max_age"`
	ContentTypeOptions bool   `yaml:"content_type_options"`
	FrameOptions       string `yaml:"frame_options"`
	ReferrerPolicy     string `yaml:"referrer_policy"`
}

type UploadConfig struct {
	Enabled     bool           `yaml:"enabled"`
	Dir         string         `yaml:"dir"`           // 上传文件存储目录
	MaxFileSize int            `yaml:"max_file_size"` // 单次上传请求硬上限（字节，含 multipart 开销）
	MaxSizeMB   map[string]int `yaml:"max_size_mb"`   // kind → 单文件上限（MB）
}

// UploadKindDefaults 各上传类别单文件默认上限（MB）。
var UploadKindDefaults = map[string]int{
	"image": 5, "video": 200, "audio": 20, "file": 50,
}

type EncryptionConfig struct {
	Enabled   bool   `yaml:"enabled"`
	KeyFile   string `yaml:"key_file"`
	Algorithm string `yaml:"algorithm"`
}

type AuthorizationConfig struct {
	Enabled           bool `yaml:"enabled"`
	DefaultDeny       bool `yaml:"default_deny"`
	EnforceServerSide bool `yaml:"enforce_server_side"`
}

type AuditConfig struct {
	Enabled                 bool   `yaml:"enabled"`
	RecordLogin             bool   `yaml:"record_login"`
	RecordLogout            bool   `yaml:"record_logout"`
	RecordFailedLogin       bool   `yaml:"record_failed_login"`
	RecordDataAccess        bool   `yaml:"record_data_access"`
	RecordDataChanges       bool   `yaml:"record_data_changes"`
	RecordPermissionChanges bool   `yaml:"record_permission_changes"`
	LogFile                 string `yaml:"log_file"`
}

type LoggingConfig struct {
	Level      string `yaml:"level"`
	File       string `yaml:"file"`
	MaxSizeMB  int    `yaml:"max_size_mb"`
	MaxBackups int    `yaml:"max_backups"`
	MaxAgeDays int    `yaml:"max_age_days"`
	Compress   bool   `yaml:"compress"`
}

type BackupConfig struct {
	Enabled           bool          `yaml:"enabled"`
	Interval          time.Duration `yaml:"interval"` // 自动备份间隔，缺省 24h
	Directory         string        `yaml:"directory"`
	RetentionDays     int           `yaml:"retention_days"`
	Encrypt           bool          `yaml:"encrypt"`
	EncryptionKeyFile string        `yaml:"encryption_key_file"`
}

type LimitsConfig struct {
	MaxConcurrentRequests int `yaml:"max_concurrent_requests"`
	MaxRequestBodySize    int `yaml:"max_request_body_size"`
	MaxConnectionsPerIP   int `yaml:"max_connections_per_ip"`
}

// Load 读取并解析配置文件。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) validate() error {
	if c.Database.Driver != "sqlite" {
		return fmt.Errorf("database.driver 仅支持 sqlite，当前为 %q", c.Database.Driver)
	}
	if c.Database.Path == "" {
		return fmt.Errorf("database.path 不能为空")
	}
	if c.Security.Session.CookieName == "" {
		c.Security.Session.CookieName = "dutymgr_session"
	}
	if c.Security.Upload.Dir == "" {
		c.Security.Upload.Dir = "data/uploads"
	}
	if c.Security.Upload.MaxFileSize <= 0 {
		c.Security.Upload.MaxFileSize = 256 << 20 // 256MB
	}
	for kind, def := range UploadKindDefaults {
		if c.Security.Upload.MaxSizeMB[kind] <= 0 {
			if c.Security.Upload.MaxSizeMB == nil {
				c.Security.Upload.MaxSizeMB = map[string]int{}
			}
			c.Security.Upload.MaxSizeMB[kind] = def
		}
	}
	return nil
}
