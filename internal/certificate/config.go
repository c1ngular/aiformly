// Package certificate 提供 cert-tool 的证书生成、签发与校验能力。
package certificate

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// CertificateConfig 对应 certConfig.yaml 中的 certificate 段。
type CertificateConfig struct {
	Organization        string   `yaml:"organization"`
	CommonName          string   `yaml:"common_name"`
	DNSSANs             []string `yaml:"dns_san"`
	IPSANs              []string `yaml:"ip_san"`
	CAValidityYears     int      `yaml:"ca_validity_years"`
	ServerValidityYears int      `yaml:"server_validity_years"`
	CAKeyBits           int      `yaml:"ca_key_bits"`
	ServerKeyBits       int      `yaml:"server_key_bits"`
}

// Config 是 certConfig.yaml 的完整结构。
type Config struct {
	Certificate CertificateConfig `yaml:"certificate"`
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
	if c.CAValidityYears <= 0 {
		c.CAValidityYears = 20
	}
	if c.ServerValidityYears <= 0 {
		c.ServerValidityYears = 10
	}
	if c.CAKeyBits <= 0 {
		c.CAKeyBits = 4096
	}
	if c.ServerKeyBits <= 0 {
		c.ServerKeyBits = 3072
	}
	return &cfg, nil
}
