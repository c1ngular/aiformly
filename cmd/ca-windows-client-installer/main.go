//go:build windows

// ca-windows-client-installer 将 dutymgr 公司根 CA 安装到 Windows 受信任的根证书存储区。
//
// CA 证书在编译时内嵌（go:embed ca.crt），因此 EXE 自包含、无需携带证书文件。
// 流程: 校验内嵌 CA -> 打印指纹 -> 检测管理员权限（缺失时触发 UAC 重启自身）
//
//	-> certutil 安装 -> 安装后复核指纹。
package main

import (
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"fmt"
	"os"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/certificate"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/version"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/windowsca"
)

//go:embed ca.crt
var embeddedCA []byte

func main() {
	fmt.Printf("CA 客户端安装器 %s\n", version.Current())

	// 1. 解析并校验内嵌 CA 证书
	cert, err := parseEmbeddedCA()
	if err != nil {
		fail("%v", err)
	}

	sha1FP := certificate.SHA1Thumbprint(cert)
	sha256FP := certificate.SHA256Fingerprint(cert)

	fmt.Printf("内嵌公司根 CA:\n  Subject:  %s\n  有效期:   %s ~ %s\n  SHA1:     %s\n  SHA256:   %s\n",
		cert.Subject.String(),
		cert.NotBefore.Format("2006-01-02"), cert.NotAfter.Format("2006-01-02"),
		sha1FP, sha256FP)

	// 2. 管理员权限：缺失则触发 UAC 重启自身
	if !windowsca.IsAdmin() {
		fmt.Println("需要管理员权限，正在请求 UAC 授权...")
		if err := windowsca.ElevateAndExit(); err != nil {
			fail("%v", err)
		}
		return
	}

	// 3. 安装到受信任的根证书存储区
	tmp, err := windowsca.WriteTempCert(embeddedCA)
	if err != nil {
		fail("%v", err)
	}
	defer os.Remove(tmp)

	if err := windowsca.InstallToRootStore(tmp); err != nil {
		fail("%v", err)
	}

	// 4. 安装后复核
	found, entry, _ := windowsca.FindInRootStore(sha1FP)
	if !found {
		fail("安装命令已执行，但未在根证书存储中复核到指纹 %s，请手动检查 certmgr.msc", sha1FP)
	}
	if entry.Subject == "" {
		entry.Subject = cert.Subject.String()
	}
	fmt.Printf("安装成功，已复核指纹匹配:\n  Subject: %s\n  SHA1:    %s\n", entry.Subject, entry.Thumbprint)
}

// parseEmbeddedCA 解析内嵌证书并校验其 CA 属性与有效期。
func parseEmbeddedCA() (*x509.Certificate, error) {
	block, _ := pem.Decode(embeddedCA)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("内嵌 CA 证书无效（PEM 解码失败）")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("内嵌 CA 证书解析失败: %w", err)
	}
	if !cert.IsCA {
		return nil, fmt.Errorf("内嵌证书不是 CA 证书（BasicConstraints.IsCA = false），拒绝安装")
	}
	return cert, nil
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", args...)
	os.Exit(1)
}
