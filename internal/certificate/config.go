// Package certificate 提供 cert-tool 的证书生成、签发与校验能力。
package certificate

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// CASettings 对应 certificate.ca 段：根 CA 参数。
type CASettings struct {
	KeyBits       int `yaml:"key_bits"`
	ValidityYears int `yaml:"validity_years"`
}

// HTTPSSettings 对应 certificate.https 段：服务端证书参数。
type HTTPSSettings struct {
	KeyBits       int `yaml:"key_bits"`
	ValidityYears int `yaml:"validity_years"`
}

// CertificateConfig 对应 certConfig.yaml 中的 certificate 段。
type CertificateConfig struct {
	Organization string     `yaml:"organization"`
	CommonName   string     `yaml:"common_name"`
	DNSSANs      []string   `yaml:"dns_san"`
	IPSANs       []string   `yaml:"ip_san"`
	CA           CASettings    `yaml:"ca"`
	HTTPS        HTTPSSettings `yaml:"https"`
}

// PathsConfig 对应 certConfig.yaml 中的 paths 段：证书文件位置。
type PathsConfig struct {
	CACert     string `yaml:"ca_cert"`
	CAKey      string `yaml:"ca_key"`
	ServerCert string `yaml:"server_cert"`
	ServerKey  string `yaml:"server_key"`
	ServerCSR  string `yaml:"server_csr"`
}

// Config 是 certConfig.yaml 的完整结构。
type Config struct {
	Certificate CertificateConfig `yaml:"certificate"`
	Paths       PathsConfig       `yaml:"paths"`
}

// Locations 是解析后的证书文件绝对/相对路径集合。
type Locations struct {
	CACert     string
	CAKey      string
	ServerCert string
	ServerKey  string
	ServerCSR  string
}

// ResolvePaths 根据配置中的 paths 段解析证书文件位置；
// 未配置的项回退到 <certsDir>/ca|https/ 下的默认位置。
func (c *Config) ResolvePaths(certsDir string) Locations {
	p := c.Paths
	loc := Locations{
		CACert:     p.CACert,
		CAKey:      p.CAKey,
		ServerCert: p.ServerCert,
		ServerKey:  p.ServerKey,
		ServerCSR:  p.ServerCSR,
	}
	caDir := filepath.Join(certsDir, "ca")
	httpsDir := filepath.Join(certsDir, "https")
	if loc.CACert == "" {
		loc.CACert = filepath.Join(caDir, "ca.crt")
	}
	if loc.CAKey == "" {
		loc.CAKey = filepath.Join(caDir, "ca.key")
	}
	if loc.ServerCert == "" {
		loc.ServerCert = filepath.Join(httpsDir, "server.crt")
	}
	if loc.ServerKey == "" {
		loc.ServerKey = filepath.Join(httpsDir, "server.key")
	}
	if loc.ServerCSR == "" {
		loc.ServerCSR = filepath.Join(httpsDir, "server.csr")
	}
	return loc
}

// LoadConfig 从 YAML 文件加载配置并填充默认值。
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if cfg.Certificate.CommonName == "" {
		return nil, fmt.Errorf("配置缺少 certificate.common_name")
	}
	c := &cfg.Certificate
	if c.Organization == "" {
		c.Organization = c.CommonName
	}
	if c.CA.KeyBits <= 0 {
		c.CA.KeyBits = 4096
	}
	if c.CA.ValidityYears <= 0 {
		c.CA.ValidityYears = 20
	}
	if c.HTTPS.KeyBits <= 0 {
		c.HTTPS.KeyBits = 3072
	}
	if c.HTTPS.ValidityYears <= 0 {
		c.HTTPS.ValidityYears = 10
	}
	return &cfg, nil
}
