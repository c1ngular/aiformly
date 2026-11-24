package certificate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func caDir(certsDir string) string {
	return filepath.Join(certsDir, "ca")
}

// CreateCA 创建新的根 CA。若已存在则报错，提示使用 ca recreate。
func CreateCA(cfg *Config, certsDir string) error {
	dir := caDir(certsDir)
	if fileExists(filepath.Join(dir, "ca.crt")) || fileExists(filepath.Join(dir, "ca.key")) {
		return fmt.Errorf("CA 已存在于 %s，如需重建请使用: cert-tool ca recreate", dir)
	}
	return buildCA(cfg, dir)
}

// RecreateCA 归档旧 CA 后重新创建。
func RecreateCA(cfg *Config, certsDir string) error {
	dir := caDir(certsDir)
	arch, err := archiveExisting(dir, "ca.key", "ca.crt")
	if err != nil {
		return err
	}
	if arch != "" {
		fmt.Printf("旧 CA 已归档到 %s\n", arch)
	}
	return buildCA(cfg, dir)
}

func buildCA(cfg *Config, dir string) error {
	c := cfg.Certificate

	key, err := rsa.GenerateKey(rand.Reader, c.CAKeyBits)
	if err != nil {
		return fmt.Errorf("生成 CA 私钥: %w", err)
	}

	serial, err := randomSerial()
	if err != nil {
		return err
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{c.Organization},
			CommonName:   c.CommonName + " Root CA",
		},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(c.CAValidityYears, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("自签 CA 证书: %w", err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录 %s: %w", dir, err)
	}
	if err := writeFilePEM(filepath.Join(dir, "ca.key"), "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), 0o600); err != nil {
		return err
	}
	if err := writeFilePEM(filepath.Join(dir, "ca.crt"), "CERTIFICATE", der, 0o644); err != nil {
		return err
	}

	fmt.Printf("CA 已创建于 %s\n  Subject: %s\n  有效期: %s ~ %s\n",
		dir, tmpl.Subject.String(),
		tmpl.NotBefore.Format("2006-01-02"), tmpl.NotAfter.Format("2006-01-02"))
	return nil
}

// CAInfo 打印 CA 证书信息。
func CAInfo(certsDir string) error {
	cert, err := readCert(filepath.Join(caDir(certsDir), "ca.crt"))
	if err != nil {
		return err
	}
	fingerprint := sha256.Sum256(cert.Raw)
	fmt.Printf("Subject:     %s\nIssuer:      %s\n序列号:       %s\n有效期:      %s ~ %s\nSHA256 指纹: %s\n密钥位数:     %d\n",
		cert.Subject.String(),
		cert.Issuer.String(),
		cert.SerialNumber,
		cert.NotBefore.Format("2006-01-02 15:04:05"), cert.NotAfter.Format("2006-01-02 15:04:05"),
		hex.EncodeToString(fingerprint[:]),
		cert.PublicKey.(*rsa.PublicKey).N.BitLen())
	return nil
}

// CAVerify 校验 CA 私钥与证书匹配、自签链有效且在有效期内。
func CAVerify(certsDir string) error {
	dir := caDir(certsDir)
	cert, err := readCert(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return err
	}
	key, err := readRSAKey(filepath.Join(dir, "ca.key"))
	if err != nil {
		return err
	}

	certKey, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || certKey.N.Cmp(key.N) != 0 || certKey.E != key.E {
		return fmt.Errorf("CA 私钥与证书不匹配")
	}
	if err := cert.CheckSignatureFrom(cert); err != nil {
		return fmt.Errorf("CA 证书自签验证失败: %w", err)
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return fmt.Errorf("CA 证书不在有效期内: %s ~ %s",
			cert.NotBefore.Format("2006-01-02"), cert.NotAfter.Format("2006-01-02"))
	}
	fmt.Println("CA 校验通过: 私钥与证书匹配，自签链有效且在有效期内")
	return nil
}
