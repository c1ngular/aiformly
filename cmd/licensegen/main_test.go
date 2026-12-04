package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseExpires(t *testing.T) {
	// 纯日期按 UTC 解析。
	if got, err := parseExpires("2026-12-31"); err != nil || got != time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC) {
		t.Errorf("parseExpires(2026-12-31) = %v, %v", got, err)
	}
	// RFC3339 原样解析。
	want, _ := time.Parse(time.RFC3339, "2026-12-31T08:30:00Z")
	if got, err := parseExpires("2026-12-31T08:30:00Z"); err != nil || !got.Equal(want) {
		t.Errorf("parseExpires(RFC3339) = %v, %v", got, err)
	}
	if _, err := parseExpires("not-a-date"); err == nil {
		t.Error("非法日期应报错")
	}
	// 前后空格应容忍。
	if _, err := parseExpires("  2026-12-31  "); err != nil {
		t.Errorf("带空格的日期应容忍，got %v", err)
	}
}

// writePKCS8Ed25519 生成 Ed25519 私钥并写入 PKCS#8 PEM 文件。
func writePKCS8Ed25519(t *testing.T, dir string) (ed25519.PrivateKey, string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "license.ed25519.key")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return priv, p
}

func TestLoadPrivateKey(t *testing.T) {
	dir := t.TempDir()

	// 合法 Ed25519 PKCS#8 私钥。
	priv, p := writePKCS8Ed25519(t, dir)
	got, err := loadPrivateKey(p)
	if err != nil {
		t.Fatalf("loadPrivateKey: %v", err)
	}
	if !got.Equal(priv) {
		t.Error("读回的私钥应与原私钥相等")
	}

	// 文件缺失。
	if _, err := loadPrivateKey(filepath.Join(dir, "missing.key")); err == nil {
		t.Error("文件缺失应报错")
	}

	// 非 PEM 内容。
	p2 := filepath.Join(dir, "garbage.key")
	_ = os.WriteFile(p2, []byte("junk"), 0o600)
	if _, err := loadPrivateKey(p2); err == nil {
		t.Error("非 PEM 文件应报错")
	}

	// RSA 私钥（类型不符）。
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	p3 := filepath.Join(dir, "rsa.key")
	_ = os.WriteFile(p3, pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: mustMarshalPKCS8(t, rsaKey),
	}), 0o600)
	if _, err := loadPrivateKey(p3); err == nil {
		t.Error("RSA 私钥应报错（要求 Ed25519）")
	}
}

func mustMarshalPKCS8(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// TestLoadPrivateKeyStdin 验证 --key - 从 stdin 读 PEM（备份回验管道用法）。
func TestLoadPrivateKeyStdin(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldStdin; _ = r.Close() }()

	go func() {
		defer w.Close()
		_, _ = w.Write(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}()

	got, err := loadPrivateKey("-")
	if err != nil {
		t.Fatalf("stdin 读取私钥: %v", err)
	}
	if !got.Equal(priv) {
		t.Error("stdin 读回的私钥应与原私钥相等")
	}
}

// TestVerifyKeyMatch 私钥↔内嵌公钥比对：随机私钥必然不匹配（内嵌公钥固定）。
func TestVerifyKeyMatch(t *testing.T) {
	_, wrong, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyKeyMatch(wrong); err == nil {
		t.Error("随机私钥与内嵌公钥应不匹配")
	}
}

func TestCheckUniqueLicenseID(t *testing.T) {
	root := t.TempDir()
	writeSite := func(name, id string) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		content := "id: " + id + "\nlicensee: 站点" + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "license.yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	siteA := writeSite("site-a", "L-001")
	siteB := writeSite("site-b", "L-002")

	// 新 ID 未被占用 → 放行。
	if err := checkUniqueLicenseID(siteA, "L-003"); err != nil {
		t.Errorf("未占用的新 ID 应放行，got %v", err)
	}
	// 本站续期沿用本站 ID → 放行（跳过自身目录）。
	if err := checkUniqueLicenseID(siteA, "L-001"); err != nil {
		t.Errorf("本站 ID 续期应放行，got %v", err)
	}
	// 他站已占用 → 拒签。
	if err := checkUniqueLicenseID(siteB, "L-001"); err == nil {
		t.Error("被 site-a 占用的 ID 应拒签")
	}
	// 无 license.yaml 的站点目录不干扰判定。
	if err := os.MkdirAll(filepath.Join(root, "site-c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkUniqueLicenseID(siteB, "L-003"); err != nil {
		t.Errorf("无台账文件的站点不应干扰判定，got %v", err)
	}
}
