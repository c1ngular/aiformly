// Package config 加载并校验 config/app.yaml 应用配置。
package config

import (
	"fmt"
	"os"
	"regexp"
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
	Backup        BackupConfig        `yaml:"backup"`
	Limits        LimitsConfig        `yaml:"limits"`
	License       LicenseConfig       `yaml:"license"`
	Bootstrap     BootstrapConfig     `yaml:"bootstrap"`
}

// LicenseConfig 授权配置（docs/license_design.md §6）。权益出自签名、策略出自代码，
// 此处仅保留文件路径一个管道项；留空 = 不启用授权校验（自有部署/dev 默认）。
type LicenseConfig struct {
	// File license 文件路径（建议 /etc/aiformly/keys/license，0600）。
	File string `yaml:"file"`
}

// AppConfig 应用级展示配置（系统名称、公司名称、界面主题等）。
type AppConfig struct {
	// Name 应用显示名称（部署后的应用名以 app.yaml 为准）：登录页/logo/浏览器标题展示；
	// 未配置时回退项目中文名。
	Name string `yaml:"name"`
	// LogoFile 每部署品牌 Logo 文件路径（svg/png/jpg/webp/gif，宽高比不限）：
	// 配置后由服务端接管 GET /logo（登录页与侧边栏头部展示，与名称并列）；
	// 留空 = 仅显示文字名称。文件缺失/不可读时请求期回退内嵌缺省图标
	//（fail-open，装饰性配置不阻断启动）。
	LogoFile string `yaml:"logo_file"`
	// Company 公司/组织名称：页脚版权信息展示；留空则只显示通用版权文案。
	Company string `yaml:"company"`
	// Theme 界面主题预设：themes/ 目录下的 CSS 文件名（不含扩展名，如 wechat-green）。
	// 留空使用内置默认；非法值或文件缺失自动回退内置默认（fail-open，不阻断启动）。
	Theme string `yaml:"theme"`
	// ThemeDir 主题 CSS 目录覆盖；留空按进程工作目录下 themes/ 解析
	//（systemd 单元已设 WorkingDirectory=<应用目录>/current，Bundle 内含 themes/）。
	ThemeDir string `yaml:"theme_dir"`
	// FaviconFile 每部署品牌图标文件路径（svg/png/ico）：配置后由服务端接管
	// /favicon.svg（登录页与浏览器标签图标）；留空使用内嵌缺省图标。
	// 文件缺失/不可读时请求期回退内嵌缺省（fail-open，装饰性配置不阻断启动）。
	FaviconFile string `yaml:"favicon_file"`
}

// AppDefaultName 系统名称缺省值（app.yaml 未配置 app.name 时回退项目中文名）。
const AppDefaultName = "内部信息管理系统"

// AppName 返回系统名称（空值回退缺省）。
func (c *Config) AppName() string {
	if c.App.Name == "" {
		return AppDefaultName
	}
	return c.App.Name
}

// AppLogoFile 返回品牌 Logo 文件路径（已去除首尾空白；可为空 = 不启用 Logo）。
func (c *Config) AppLogoFile() string {
	return strings.TrimSpace(c.App.LogoFile)
}

// AppCompany 返回公司/组织名称（已去除首尾空白；可为空）。
func (c *Config) AppCompany() string {
	return strings.TrimSpace(c.App.Company)
}

// themeNameRE 主题预设名白名单：小写字母/数字开头，仅小写字母、数字、短横线、
// 下划线，最长 64 字符；禁止路径分隔符与点号，从源头杜绝目录穿越。
var themeNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// AppTheme 返回生效的主题预设名（已转小写清洗）；空、内置默认别名或非法值
// 返回空串（使用内置默认主题）。主题属装饰性配置，一律 fail-open。
func (c *Config) AppTheme() string {
	name := strings.ToLower(strings.TrimSpace(c.App.Theme))
	if name == "" || name == "default" || name == "none" || !themeNameRE.MatchString(name) {
		return ""
	}
	return name
}

// AppThemeDir 返回主题 CSS 目录：显式配置优先（相对路径按进程工作目录解析），
// 缺省 themes/（systemd 单元设置 WorkingDirectory=<应用目录>/current）。
func (c *Config) AppThemeDir() string {
	if dir := strings.TrimSpace(c.App.ThemeDir); dir != "" {
		return dir
	}
	return "themes"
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
	// CSPEnabled 是否下发 Content-Security-Policy；nil（未配置）= 开启，
	// 只有显式 false 才关闭（策略可用 CSP 字段覆盖，见 middleware.DefaultCSP）。
	CSPEnabled *bool `yaml:"csp_enabled"`
	// CSP 自定义策略；留空使用内置默认策略。
	CSP string `yaml:"csp"`
}

type UploadConfig struct {
	Enabled     bool           `yaml:"enabled"`
	Dir         string         `yaml:"dir"`           // 上传文件存储目录
	MaxFileSize int            `yaml:"max_file_size"` // 单次上传请求硬上限（字节，含 multipart 开销）
	MaxSizeMB   map[string]int `yaml:"max_size_mb"`   // kind → 单文件上限（MB）
}

// UploadKindDefaults 各上传类别单文件默认上限（MB）。
var UploadKindDefaults = map[string]int{
	"image": 5, "video": 200, "audio": 20, "document": 50, "archive": 200,
}

// AuthorizationConfig 授权开关。**未配置即开启**（fail-closed）：只有显式写
// `authorization.enabled: false` 才关闭（仅供本地开发/演练）。历史上的零值
// 默认关闭会让漏配 authorization 段的部署无声地失去全部权限校验。
type AuthorizationConfig struct {
	Enabled bool `yaml:"enabled"`
	// configured 记录 yaml 里是否显式写了 enabled（缺省值由 applyDefaults 决定）。
	configured bool
}

// UnmarshalYAML 只在显式写了 enabled 时采纳其值；段内未写则留给 applyDefaults。
// （authorization 段整体缺失或为 null 时 yaml 不会调用本方法，同样走缺省。）
func (c *AuthorizationConfig) UnmarshalYAML(value *yaml.Node) error {
	var raw struct {
		Enabled *bool `yaml:"enabled"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	if raw.Enabled == nil {
		return nil
	}
	c.Enabled = *raw.Enabled
	c.configured = true
	return nil
}

// applyDefaults 未显式配置时开启授权。
func (c *AuthorizationConfig) applyDefaults() {
	if !c.configured {
		c.Enabled = true
	}
}

type AuditConfig struct {
	Enabled           bool `yaml:"enabled"`
	RecordLogin       bool `yaml:"record_login"`
	RecordLogout      bool `yaml:"record_logout"`
	RecordFailedLogin bool `yaml:"record_failed_login"`
	RecordDataChanges bool `yaml:"record_data_changes"`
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
	// MaxRequestBodySize 全局请求体硬上限（字节，含 multipart 开销）。
	// 上传接口在此之下再按 max_file_size+64KiB 收紧，取值须不小于该值。
	MaxRequestBodySize int `yaml:"max_request_body_size"`
}

// BootstrapConfig 首次引导配置：仅在数据库零管理员时生效一次；
// 已有管理员时整段忽略，不回填、不触碰任何现存账号。
type BootstrapConfig struct {
	Admin BootstrapAdminConfig `yaml:"admin"`
}

// BootstrapAdminConfig 内置管理员初始信息。角色固定 systemadmin（角色值不做配置化）。
// 初始密码来源优先级：password_file > password > 随机生成（随机时仅启动日志打印一次）。
type BootstrapAdminConfig struct {
	// Username 登录名：创建后即为保留用户名（建号接口拒绝同名）。
	Username string `yaml:"username"`
	// DisplayName 姓名。
	DisplayName string `yaml:"display_name"`
	// Password 明文初始密码（与 PasswordFile 互斥，同时配置启动报错）。
	Password string `yaml:"password"`
	// PasswordFile 外部密码文件路径（建议 chmod 600，内容去除首尾空白后为密码）。
	PasswordFile string `yaml:"password_file"`
	// Email 邮箱（选填，不做格式校验，与建号接口行为一致）。
	Email string `yaml:"email"`
	// Phone 手机号（选填，非空时须为 1 开头的 11 位数字）。
	Phone string `yaml:"phone"`
}

// DefaultBuiltinAdminUsername 内置管理员登录名缺省值。
const DefaultBuiltinAdminUsername = "admin"

// DefaultBuiltinAdminDisplayName 内置管理员姓名缺省值。
const DefaultBuiltinAdminDisplayName = "系统管理员"

// bootstrapUsernameRE 与 api.validUsername 同语义：字母/数字/_/-/.，长度 1-64（不含中文）。
var bootstrapUsernameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// bootstrapPhoneRE 与 api.phoneRE 同语义：1 开头的 11 位数字。
var bootstrapPhoneRE = regexp.MustCompile(`^1\d{10}$`)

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
	// 授权开关缺省开启（fail-closed），必须先于任何校验/使用
	c.Authorization.applyDefaults()
	if c.Database.Driver != "sqlite" {
		return fmt.Errorf("database.driver 仅支持 sqlite，当前为 %q", c.Database.Driver)
	}
	if c.Database.Path == "" {
		return fmt.Errorf("database.path 不能为空")
	}
	c.License.File = strings.TrimSpace(c.License.File)
	if c.Security.Session.CookieName == "" {
		c.Security.Session.CookieName = "aiformly_session"
	}
	if c.Security.Password.MinLength <= 0 {
		// 未配置时按 NIST SP 800-63B 建议取 8；app.yaml 显式配置优先
		c.Security.Password.MinLength = 8
	}
	// 首次引导：内置管理员信息清洗与 fail-fast 校验（错配置拒绝启动，优于引导中途失败）
	b := &c.Bootstrap.Admin
	b.Username = strings.TrimSpace(b.Username)
	if b.Username == "" {
		b.Username = DefaultBuiltinAdminUsername
	}
	if !bootstrapUsernameRE.MatchString(b.Username) {
		return fmt.Errorf("bootstrap.admin.username 只能包含字母、数字、_、-、.，长度 1-64（不含中文）")
	}
	b.DisplayName = strings.TrimSpace(b.DisplayName)
	if b.DisplayName == "" {
		b.DisplayName = DefaultBuiltinAdminDisplayName
	}
	b.Email = strings.TrimSpace(b.Email)
	b.Phone = strings.TrimSpace(b.Phone)
	if b.Phone != "" && !bootstrapPhoneRE.MatchString(b.Phone) {
		return fmt.Errorf("bootstrap.admin.phone 格式不正确（1 开头的 11 位数字）")
	}
	b.Password = strings.TrimSpace(b.Password)
	b.PasswordFile = strings.TrimSpace(b.PasswordFile)
	if b.Password != "" && b.PasswordFile != "" {
		return fmt.Errorf("bootstrap.admin.password 与 password_file 只能配置其一")
	}
	if b.Password != "" && len(b.Password) < c.Security.Password.MinLength {
		return fmt.Errorf("bootstrap.admin.password 长度不得小于 security.password.min_length（当前 %d）",
			c.Security.Password.MinLength)
	}
	// 开启登录限流但未配窗口时补缺省 1m
	if c.Security.Login.RateLimit > 0 && c.Security.Login.RateLimitWindow <= 0 {
		c.Security.Login.RateLimitWindow = time.Minute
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
	if c.Limits.MaxRequestBodySize <= 0 {
		// 缺省 = 上传硬上限(256MiB) + 64KiB multipart 开销
		c.Limits.MaxRequestBodySize = 256<<20 + 64<<10
	}
	return nil
}
