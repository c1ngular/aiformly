package certificate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newCCfg 返回带 DNS/IP SAN 的测试配置（2048 位密钥缩短生成耗时）。
func newCCfg() *Config {
	return &Config{Certificate: CertificateConfig{
		Organization: "Test Org",
		CommonName:   "test-host",
		DNSSANs:      []string{"example.com", "api.example.com"},
		IPSANs:       []string{"127.0.0.1", "10.1.2.3"},
		CA:           CASettings{KeyBits: 2048, ValidityYears: 1},
		HTTPS:        HTTPSSettings{KeyBits: 2048, ValidityYears: 1},
	}}
}

// newCCA 在临时目录创建测试 CA，返回配置与路径集合。
func newCCA(t *testing.T) (*Config, Locations) {
	t.Helper()
	dir := t.TempDir()
	cfg := newCCfg()
	loc := Locations{
		CACert:     filepath.Join(dir, "ca", "ca.crt"),
		CAKey:      filepath.Join(dir, "ca", "ca.key"),
		ServerCert: filepath.Join(dir, "https", "server.crt"),
		ServerKey:  filepath.Join(dir, "https", "server.key"),
		ServerCSR:  filepath.Join(dir, "https", "server.csr"),
	}
	if err := CreateCA(cfg, loc); err != nil {
		t.Fatalf("CreateCA: %v", err)
	}
	return cfg, loc
}

func TestParseSANs(t *testing.T) {
	ips, dns, err := parseSANs(CertificateConfig{
		IPSANs:  []string{"127.0.0.1", "::1"},
		DNSSANs: []string{"a.example.com"},
	})
	if err != nil {
		t.Fatalf("parseSANs: %v", err)
	}
	if len(ips) != 2 || !ips[0].Equal(net.ParseIP("127.0.0.1")) || !ips[1].Equal(net.ParseIP("::1")) {
		t.Errorf("IP SAN 解析错误: %v", ips)
	}
	if len(dns) != 1 || dns[0] != "a.example.com" {
		t.Errorf("DNS SAN 应原样透传: %v", dns)
	}

	if _, _, err := parseSANs(CertificateConfig{IPSANs: []string{"not-an-ip"}}); err == nil {
		t.Error("无效 IP SAN 应报错")
	}

	ips, dns, err = parseSANs(CertificateConfig{})
	if err != nil || len(ips) != 0 || len(dns) != 0 {
		t.Errorf("空配置应返回空列表: ips=%v dns=%v err=%v", ips, dns, err)
	}
}

func TestServerCSRSignVerify(t *testing.T) {
	cfg, loc := newCCA(t)

	// 生成 CSR：Subject 与 SAN 必须与配置一致。
	if err := CreateServerCSR(cfg, loc); err != nil {
		t.Fatalf("CreateServerCSR: %v", err)
	}
	der, err := readPEM(loc.ServerCSR, "CERTIFICATE REQUEST")
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		t.Fatalf("解析 CSR: %v", err)
	}
	if csr.Subject.CommonName != "test-host" || len(csr.Subject.Organization) != 1 || csr.Subject.Organization[0] != "Test Org" {
		t.Errorf("CSR Subject 错误: %v", csr.Subject)
	}
	wantIPs, wantDNS, err := parseSANs(cfg.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	if len(csr.IPAddresses) != len(wantIPs) {
		t.Fatalf("CSR IP SAN 数量错误: %v", csr.IPAddresses)
	}
	for i := range wantIPs {
		if !csr.IPAddresses[i].Equal(wantIPs[i]) {
			t.Errorf("CSR IP SAN[%d] = %s, want %s", i, csr.IPAddresses[i], wantIPs[i])
		}
	}
	if strings.Join(csr.DNSNames, ",") != strings.Join(wantDNS, ",") {
		t.Errorf("CSR DNS SAN = %v, want %v", csr.DNSNames, wantDNS)
	}

	// 服务端私钥已落盘且可解析。
	if _, err := readRSAKey(loc.ServerKey); err != nil {
		t.Fatalf("服务端私钥应可解析: %v", err)
	}

	// 已存在时重复创建必须拒绝（防误覆盖）。
	if err := CreateServerCSR(cfg, loc); err == nil {
		t.Error("密钥/CSR 已存在时 CreateServerCSR 应报错")
	}

	// 用 CA 签发服务端证书。
	if err := SignServerCert(cfg, loc); err != nil {
		t.Fatalf("SignServerCert: %v", err)
	}
	cert, err := readCert(loc.ServerCert)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := readCert(loc.CACert)
	if err != nil {
		t.Fatal(err)
	}
	if err := cert.CheckSignatureFrom(caCert); err != nil {
		t.Errorf("证书应由测试 CA 签发: %v", err)
	}
	if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Errorf("ExtKeyUsage 应为 ServerAuth: %v", cert.ExtKeyUsage)
	}
	if d := time.Until(cert.NotAfter); d < 360*24*time.Hour || d > 370*24*time.Hour {
		t.Errorf("有效期应约 1 年, got %v", d)
	}

	// 全量校验通过（含私钥匹配分支）。
	if err := VerifyServerCert(cfg, loc); err != nil {
		t.Fatalf("VerifyServerCert: %v", err)
	}

	// 私钥换成别的密钥必须报不匹配。
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFilePEM(loc.ServerKey, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(otherKey), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyServerCert(cfg, loc); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Errorf("服务端私钥与证书不匹配应报错, got %v", err)
	}

	// 私钥文件缺失时跳过匹配检查仍应通过。
	if err := os.Remove(loc.ServerKey); err != nil {
		t.Fatal(err)
	}
	if err := VerifyServerCert(cfg, loc); err != nil {
		t.Fatalf("无私钥文件时 VerifyServerCert 应跳过匹配检查: %v", err)
	}

	// 配置的 SAN 与证书不一致必须报错。
	cfgSAN := newCCfg()
	cfgSAN.Certificate.DNSSANs = []string{"other.example.com"}
	if err := VerifyServerCert(cfgSAN, loc); err == nil || !strings.Contains(err.Error(), "SAN 校验失败") {
		t.Errorf("SAN 不一致应报错, got %v", err)
	}

	// 换用另一个 CA 时证书链验证必须失败。
	dir2 := t.TempDir()
	loc2 := Locations{CACert: filepath.Join(dir2, "ca.crt"), CAKey: filepath.Join(dir2, "ca.key")}
	if err := CreateCA(cfg, loc2); err != nil {
		t.Fatalf("CreateCA(第二个): %v", err)
	}
	locChain := loc
	locChain.CACert = loc2.CACert
	if err := VerifyServerCert(cfg, locChain); err == nil || !strings.Contains(err.Error(), "证书链验证失败") {
		t.Errorf("非本 CA 签发应报证书链失败, got %v", err)
	}
}

// TestSignServerCertClampToCA 短有效期 CA 签发长有效期请求时，
// 服务端证书 NotAfter 必须被钳制为 CA 的 NotAfter（不得比 CA 更长寿）。
func TestSignServerCertClampToCA(t *testing.T) {
	cfg, loc := newCCA(t)
	cfg.Certificate.HTTPS.ValidityYears = 5 // 请求 5 年，远超 1 年 CA

	if err := CreateServerCSR(cfg, loc); err != nil {
		t.Fatalf("CreateServerCSR: %v", err)
	}
	if err := SignServerCert(cfg, loc); err != nil {
		t.Fatalf("SignServerCert: %v", err)
	}
	cert, err := readCert(loc.ServerCert)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := readCert(loc.CACert)
	if err != nil {
		t.Fatal(err)
	}
	if !cert.NotAfter.Equal(caCert.NotAfter) {
		t.Errorf("证书 NotAfter 应钳制为 CA 有效期: cert=%v ca=%v", cert.NotAfter, caCert.NotAfter)
	}
}

func TestSignServerCertMissingInputs(t *testing.T) {
	_, loc := newCCA(t)

	// CA 缺失。
	if err := SignServerCert(newCCfg(), Locations{ServerCSR: loc.ServerCSR}); err == nil {
		t.Error("缺少 CA 时 SignServerCert 应报错")
	}
	// CSR 缺失。
	cfg := newCCfg()
	if err := SignServerCert(cfg, Locations{CACert: loc.CACert, CAKey: loc.CAKey}); err == nil {
		t.Error("缺少 CSR 时 SignServerCert 应报错")
	}
	// CSR 内容损坏（非 PEM）。
	badCSR := filepath.Join(t.TempDir(), "server.csr")
	if err := os.WriteFile(badCSR, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SignServerCert(cfg, Locations{CACert: loc.CACert, CAKey: loc.CAKey, ServerCSR: badCSR}); err == nil {
		t.Error("损坏的 CSR 应报错")
	}
}

func TestRecreateServerCSR(t *testing.T) {
	cfg, loc := newCCA(t)
	if err := CreateServerCSR(cfg, loc); err != nil {
		t.Fatalf("CreateServerCSR: %v", err)
	}
	if err := SignServerCert(cfg, loc); err != nil {
		t.Fatalf("SignServerCert: %v", err)
	}
	oldCert, err := readCert(loc.ServerCert)
	if err != nil {
		t.Fatal(err)
	}

	// Recreate 归档旧 key/csr/cert 后重新生成。
	if err := RecreateServerCSR(cfg, loc); err != nil {
		t.Fatalf("RecreateServerCSR: %v", err)
	}
	if fileExists(loc.ServerCert) {
		t.Error("归档后旧证书应不在原位")
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(loc.ServerKey), "archive", "*", "server.*"))
	if err != nil || len(matches) != 3 {
		t.Fatalf("归档目录应包含 server.key/csr/crt 共 3 个文件, got %d (err=%v)", len(matches), err)
	}

	// 新 CSR 再次签发应得到新证书（新密钥对），且全量校验通过。
	if err := SignServerCert(cfg, loc); err != nil {
		t.Fatalf("重建后 SignServerCert: %v", err)
	}
	newCert, err := readCert(loc.ServerCert)
	if err != nil {
		t.Fatal(err)
	}
	if newCert.Equal(oldCert) {
		t.Error("重建后应签发新证书而非复用旧证书")
	}
	if err := VerifyServerCert(cfg, loc); err != nil {
		t.Fatalf("重建后 VerifyServerCert: %v", err)
	}
}
