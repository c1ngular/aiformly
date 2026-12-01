package certificate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// parseSANs 将配置中的 ip_san / dns_san 解析为 IP 与域名列表。
func parseSANs(c CertificateConfig) ([]net.IP, []string, error) {
	var ips []net.IP
	for _, s := range c.IPSANs {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, nil, fmt.Errorf("无效的 IP SAN: %s", s)
		}
		ips = append(ips, ip)
	}
	return ips, c.DNSSANs, nil
}

// CreateServerCSR 生成服务端私钥与 CSR。若已存在则报错，提示使用 https recreate。
func CreateServerCSR(cfg *Config, loc Locations) error {
	if fileExists(loc.ServerKey) || fileExists(loc.ServerCSR) {
		return fmt.Errorf("服务端密钥/CSR 已存在 (%s / %s)，如需重建请使用: cert-tool https recreate", loc.ServerKey, loc.ServerCSR)
	}
	return buildServerCSR(cfg, loc)
}

// RecreateServerCSR 归档旧文件后重新生成服务端私钥与 CSR。
func RecreateServerCSR(cfg *Config, loc Locations) error {
	arch, err := archiveFiles(loc.ServerKey, loc.ServerCSR, loc.ServerCert)
	if err != nil {
		return err
	}
	if arch != "" {
		fmt.Printf("旧服务端证书文件已归档到 %s\n", arch)
	}
	return buildServerCSR(cfg, loc)
}

func buildServerCSR(cfg *Config, loc Locations) error {
	c := cfg.Certificate

	key, err := rsa.GenerateKey(rand.Reader, c.HTTPS.KeyBits)
	if err != nil {
		return fmt.Errorf("生成服务端私钥: %w", err)
	}

	ips, dns, err := parseSANs(c)
	if err != nil {
		return err
	}

	csrTmpl := &x509.CertificateRequest{
		Subject: pkix.Name{
			Organization: []string{c.Organization},
			CommonName:   c.CommonName,
		},
		IPAddresses: ips,
		DNSNames:    dns,
	}

	der, err := x509.CreateCertificateRequest(rand.Reader, csrTmpl, key)
	if err != nil {
		return fmt.Errorf("生成 CSR: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(loc.ServerKey), 0o755); err != nil {
		return fmt.Errorf("创建目录 %s: %w", filepath.Dir(loc.ServerKey), err)
	}
	if err := writeFilePEM(loc.ServerKey, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), 0o600); err != nil {
		return err
	}
	if err := writeFilePEM(loc.ServerCSR, "CERTIFICATE REQUEST", der, 0o644); err != nil {
		return err
	}

	fmt.Printf("服务端密钥与 CSR 已生成\n  私钥:    %s\n  CSR:     %s\n  Subject: %s\n  IP SAN:  %v\n  DNS SAN: %v\n",
		loc.ServerKey, loc.ServerCSR, csrTmpl.Subject.String(), c.IPSANs, c.DNSSANs)
	return nil
}

// SignServerCert 使用本地 CA 签发服务端证书，SAN 与有效期继承配置。
func SignServerCert(cfg *Config, loc Locations) error {
	caCert, err := readCert(loc.CACert)
	if err != nil {
		return fmt.Errorf("读取 CA 证书: %w（请先执行 cert-tool ca create）", err)
	}
	caKey, err := readRSAKey(loc.CAKey)
	if err != nil {
		return fmt.Errorf("读取 CA 私钥: %w", err)
	}

	derCSR, err := readPEM(loc.ServerCSR, "CERTIFICATE REQUEST")
	if err != nil {
		return fmt.Errorf("读取 CSR: %w（请先执行 cert-tool https create）", err)
	}
	csr, err := x509.ParseCertificateRequest(derCSR)
	if err != nil {
		return fmt.Errorf("解析 CSR: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return fmt.Errorf("CSR 签名校验失败: %w", err)
	}

	c := cfg.Certificate
	serial, err := randomSerial()
	if err != nil {
		return err
	}
	now := time.Now()
	// 服务端有效期取请求有效期与 CA 有效期的较小值：临近 CA 过期签发的证书
	// 不得比 CA 更长寿，否则 CA 过期后链式验证会失败。
	notAfter := now.AddDate(c.HTTPS.ValidityYears, 0, 0)
	if notAfter.After(caCert.NotAfter) {
		notAfter = caCert.NotAfter
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               csr.Subject,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           csr.IPAddresses,
		DNSNames:              csr.DNSNames,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, csr.PublicKey, caKey)
	if err != nil {
		return fmt.Errorf("签发证书: %w", err)
	}

	if err := writeFilePEM(loc.ServerCert, "CERTIFICATE", der, 0o644); err != nil {
		return err
	}

	fmt.Printf("服务端证书已签发: %s\n  有效期: %s ~ %s\n  IP SAN:  %v\n  DNS SAN: %v\n",
		loc.ServerCert,
		tmpl.NotBefore.Format("2006-01-02"), tmpl.NotAfter.Format("2006-01-02"),
		csr.IPAddresses, csr.DNSNames)
	return nil
}

// VerifyServerCert 用 CA 验证服务端证书：证书链、有效期、SAN 与配置一致、私钥与证书匹配。
func VerifyServerCert(cfg *Config, loc Locations) error {
	cert, err := readCert(loc.ServerCert)
	if err != nil {
		return err
	}
	caCert, err := readCert(loc.CACert)
	if err != nil {
		return err
	}

	if err := cert.CheckSignatureFrom(caCert); err != nil {
		return fmt.Errorf("证书链验证失败（非本 CA 签发）: %w", err)
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return fmt.Errorf("服务端证书不在有效期内: %s ~ %s",
			cert.NotBefore.Format("2006-01-02"), cert.NotAfter.Format("2006-01-02"))
	}

	c := cfg.Certificate
	var problems []string
	wantIPs, wantDNS, err := parseSANs(c)
	if err != nil {
		return err
	}
	certIPs := map[string]bool{}
	for _, ip := range cert.IPAddresses {
		certIPs[ip.String()] = true
	}
	for _, ip := range wantIPs {
		if !certIPs[ip.String()] {
			problems = append(problems, fmt.Sprintf("证书缺少 IP SAN: %s", ip))
		}
	}
	certDNS := map[string]bool{}
	for _, d := range cert.DNSNames {
		certDNS[d] = true
	}
	for _, d := range wantDNS {
		if !certDNS[d] {
			problems = append(problems, fmt.Sprintf("证书缺少 DNS SAN: %s", d))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("SAN 校验失败:\n  %v", problems)
	}

	// 校验私钥与证书匹配
	if fileExists(loc.ServerKey) {
		key, err := readRSAKey(loc.ServerKey)
		if err != nil {
			return err
		}
		certKey, ok := cert.PublicKey.(*rsa.PublicKey)
		if !ok || certKey.N.Cmp(key.N) != 0 || certKey.E != key.E {
			return fmt.Errorf("服务端私钥与证书不匹配: %s", loc.ServerKey)
		}
	}

	fmt.Printf("服务端证书校验通过\n  文件:      %s\n  证书链:    由本 CA 签发且在有效期内\n  IP SAN:    %v\n  DNS SAN:   %v\n  序列号:     %s\n",
		loc.ServerCert, cert.IPAddresses, cert.DNSNames, cert.SerialNumber)
	return nil
}
