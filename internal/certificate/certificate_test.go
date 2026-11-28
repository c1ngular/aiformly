package certificate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pemEncode 将 DER 数据编码为 PEM 字节。
func pemEncode(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

// makeSelfSigned 生成内存自签证书，供指纹/读取测试使用。
func makeSelfSigned(t *testing.T) *x509.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("生成密钥: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-cert"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("自签证书: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("解析证书: %v", err)
	}
	return cert
}

func TestNormalizeThumbprint(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"aabbcc", "AABBCC"},
		{"aa:bb:cc", "AABBCC"},
		{"aa bb cc", "AABBCC"},
		{" aA:bB cC ", "AABBCC"},
	}
	for _, c := range cases {
		if got := NormalizeThumbprint(c.in); got != c.want {
			t.Errorf("NormalizeThumbprint(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFingerprints(t *testing.T) {
	cert := makeSelfSigned(t)

	sum := sha256.Sum256(cert.Raw)
	want := strings.ToUpper(hex.EncodeToString(sum[:]))
	if got := SHA256Fingerprint(cert); got != want {
		t.Errorf("SHA256Fingerprint = %q, want %q", got, want)
	}

	// 指纹必须无分隔符且全大写（与展示/比对约定一致）。
	for _, fp := range []string{SHA256Fingerprint(cert), SHA1Thumbprint(cert)} {
		if fp != strings.ToUpper(fp) {
			t.Errorf("指纹 %q 含小写字符", fp)
		}
		if strings.ContainsAny(fp, ":- ") {
			t.Errorf("指纹 %q 含分隔符", fp)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	// 缺 common_name 必须报错。
	path := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(path, []byte("paths: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("缺少 common_name 的配置应报错")
	}

	// 合法配置应填充默认值。
	path = filepath.Join(t.TempDir(), "ok.yaml")
	content := "certificate:\n  common_name: demo\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	c := cfg.Certificate
	if c.Organization != "demo" {
		t.Errorf("Organization 默认应取 common_name，got %q", c.Organization)
	}
	if c.CA.KeyBits != 4096 || c.CA.ValidityYears != 20 {
		t.Errorf("CA 默认值错误: %+v", c.CA)
	}
	if c.HTTPS.KeyBits != 3072 || c.HTTPS.ValidityYears != 10 {
		t.Errorf("HTTPS 默认值错误: %+v", c.HTTPS)
	}
}

func TestResolvePaths(t *testing.T) {
	// 未配置 paths 时回退到 certsDir/ca|https 默认位置。
	cfg := &Config{}
	loc := cfg.ResolvePaths("/certs")
	for _, check := range []struct{ got, want string }{
		{loc.CACert, filepath.Join("/certs", "ca", "ca.crt")},
		{loc.CAKey, filepath.Join("/certs", "ca", "ca.key")},
		{loc.ServerCert, filepath.Join("/certs", "https", "server.crt")},
		{loc.ServerKey, filepath.Join("/certs", "https", "server.key")},
		{loc.ServerCSR, filepath.Join("/certs", "https", "server.csr")},
	} {
		if check.got != check.want {
			t.Errorf("ResolvePaths 回退路径 = %q, want %q", check.got, check.want)
		}
	}

	// 显式配置原样保留。
	cfg = &Config{Paths: PathsConfig{CACert: "/x/ca.crt"}}
	if loc := cfg.ResolvePaths("/certs"); loc.CACert != "/x/ca.crt" {
		t.Errorf("显式路径应原样保留，got %q", loc.CACert)
	}
}

func TestReadCertificateFile(t *testing.T) {
	cert := makeSelfSigned(t)
	dir := t.TempDir()

	// 合法证书文件。
	p := filepath.Join(dir, "ok.crt")
	if err := os.WriteFile(p, pemEncode("CERTIFICATE", cert.Raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadCertificateFile(p)
	if err != nil {
		t.Fatalf("ReadCertificateFile: %v", err)
	}
	if !got.Equal(cert) {
		t.Error("读回的证书应与原证书相等")
	}

	// 非 PEM 内容。
	p = filepath.Join(dir, "garbage.crt")
	_ = os.WriteFile(p, []byte("not a pem"), 0o600)
	if _, err := ReadCertificateFile(p); err == nil {
		t.Error("非 PEM 文件应报错")
	}

	// PEM 类型错误（私钥当证书读）。
	p = filepath.Join(dir, "wrongtype.crt")
	_ = os.WriteFile(p, pemEncode("PRIVATE KEY", cert.Raw), 0o600)
	if _, err := ReadCertificateFile(p); err == nil {
		t.Error("PEM 类型错误应报错")
	}

	// 文件缺失。
	if _, err := ReadCertificateFile(filepath.Join(dir, "missing.crt")); err == nil {
		t.Error("文件缺失应报错")
	}
}

func TestCreateCAAndVerify(t *testing.T) {
	dir := t.TempDir()
	loc := Locations{
		CACert: filepath.Join(dir, "ca", "ca.crt"),
		CAKey:  filepath.Join(dir, "ca", "ca.key"),
	}
	cfg := &Config{Certificate: CertificateConfig{
		Organization: "Test Org",
		CommonName:   "Test",
		CA:           CASettings{KeyBits: 2048, ValidityYears: 1},
	}}

	// 首次创建成功，随后自校验通过。
	if err := CreateCA(cfg, loc); err != nil {
		t.Fatalf("CreateCA: %v", err)
	}
	if err := CAVerify(loc); err != nil {
		t.Fatalf("CAVerify: %v", err)
	}

	// 已存在时 CreateCA 必须拒绝（防误覆盖）。
	if err := CreateCA(cfg, loc); err == nil {
		t.Error("CA 已存在时 CreateCA 应报错")
	}

	// RecreateCA 归档旧文件后重建，新 CA 仍可通过校验。
	if err := RecreateCA(cfg, loc); err != nil {
		t.Fatalf("RecreateCA: %v", err)
	}
	if err := CAVerify(loc); err != nil {
		t.Fatalf("重建后 CAVerify: %v", err)
	}

	// 归档目录必须包含旧的 ca.crt 与 ca.key。
	matches, err := filepath.Glob(filepath.Join(dir, "ca", "archive", "*", "ca.*"))
	if err != nil || len(matches) < 2 {
		t.Fatalf("归档目录应包含旧 CA 文件，got %d 个（err=%v）", len(matches), err)
	}

	// CA 文件权限：私钥 0600，证书 0644。
	if fi, err := os.Stat(loc.CAKey); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("CA 私钥权限应为 0600，got %v (err=%v)", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(loc.CACert); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("CA 证书权限应为 0644，got %v (err=%v)", fi.Mode().Perm(), err)
	}
}
