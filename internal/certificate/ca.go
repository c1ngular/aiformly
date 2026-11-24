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

// CreateCA 创建新的根 CA。若已存在则报错，提示使用 ca recreate。
func CreateCA(cfg *Config, loc Locations) error {
	if fileExists(loc.CACert) || fileExists(loc.CAKey) {
		return fmt.Errorf("CA 已存在 (%s / %s)，如需重建请使用: cert-tool ca recreate", loc.CACert, loc.CAKey)
	}
	return buildCA(cfg, loc)
}

// RecreateCA 归档旧 CA 后重新创建。
func RecreateCA(cfg *Config, loc Locations) error {
	arch, err := archiveFiles(loc.CAKey, loc.CACert)
	if err != nil {
		return err
	}
	if arch != "" {
		fmt.Printf("旧 CA 已归档到 %s\n", arch)
		fmt.Println("注意: 旧 CA 签发的服务端证书已失效，请执行 cert-tool https recreate && cert-tool https sign 重新签发")
	}
	return buildCA(cfg, loc)
}

func buildCA(cfg *Config, loc Locations) error {
	c := cfg.Certificate

	key, err := rsa.GenerateKey(rand.Reader, c.CA.KeyBits)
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
		NotAfter:              now.AddDate(c.CA.ValidityYears, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("自签 CA 证书: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(loc.CACert), 0o755); err != nil {
		return fmt.Errorf("创建目录 %s: %w", filepath.Dir(loc.CACert), err)
	}
	if err := writeFilePEM(loc.CAKey, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), 0o600); err != nil {
		return err
	}
	if err := writeFilePEM(loc.CACert, "CERTIFICATE", der, 0o644); err != nil {
		return err
	}

	fmt.Printf("CA 已创建: %s\n  Subject: %s\n  有效期: %s ~ %s\n",
		loc.CACert, tmpl.Subject.String(),
		tmpl.NotBefore.Format("2006-01-02"), tmpl.NotAfter.Format("2006-01-02"))
	return nil
}

// CAInfo 打印 CA 证书信息。
func CAInfo(loc Locations) error {
	cert, err := readCert(loc.CACert)
	if err != nil {
		return err
	}
	fingerprint := sha256.Sum256(cert.Raw)
	keyBits := 0
	if key, ok := cert.PublicKey.(*rsa.PublicKey); ok {
		keyBits = key.N.BitLen()
	}
	fmt.Printf("文件:        %s\nSubject:     %s\nIssuer:      %s\n序列号:       %s\n有效期:      %s ~ %s\nSHA256 指纹: %s\n密钥位数:     %d\n",
		loc.CACert,
		cert.Subject.String(),
		cert.Issuer.String(),
		cert.SerialNumber,
		cert.NotBefore.Format("2006-01-02 15:04:05"), cert.NotAfter.Format("2006-01-02 15:04:05"),
		hex.EncodeToString(fingerprint[:]),
		keyBits)
	return nil
}

// CAVerify 校验 CA 私钥与证书匹配、自签链有效且在有效期内。
func CAVerify(loc Locations) error {
	cert, err := readCert(loc.CACert)
	if err != nil {
		return err
	}
	key, err := readRSAKey(loc.CAKey)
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
