//go:build windows

// ca-windows-client-uninstaller 从 Windows 受信任的根证书存储区移除 dutymgr 公司根 CA。
//
// CA 证书在编译时内嵌（go:embed ca.crt）；卸载时读取内嵌证书的 SHA1 指纹，
// 在根存储中精确查找，只删除与公司 CA 完全匹配的证书，不影响其他根证书。
// 需要 Windows + 管理员权限（缺失时自动触发 UAC）。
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
	fmt.Printf("CA 客户端卸载器 %s\n", version.Current())

	// 1. 读取内嵌 CA 证书指纹
	cert, err := parseEmbeddedCA()
	if err != nil {
		fail("%v", err)
	}
	sha1FP := certificate.SHA1Thumbprint(cert)

	fmt.Printf("公司根 CA:\n  Subject: %s\n  SHA1:    %s\n",
		cert.Subject.String(), sha1FP)

	// 2. 在根证书存储中精确查找
	found, entry, listed := windowsca.FindInRootStore(sha1FP)
	if listed == 0 {
		// 枚举失败（输出格式变化等），退化为直接按指纹删除：
		// certutil 按完整指纹精确匹配，仍然只会删除公司 CA。
		fmt.Println("根存储枚举不可用，直接按指纹精确删除...")
		if err := windowsca.RemoveFromRootStore(sha1FP); err != nil {
			fail("%v", err)
		}
		fmt.Printf("指纹 %s 已从根证书存储移除\n", sha1FP)
		return
	}
	if !found {
		fmt.Println("公司 CA 未安装到本机根证书存储，无需卸载")
		return
	}
	if entry.Subject != "" {
		fmt.Printf("已定位到匹配条目: %s\n", entry.Subject)
	}

	// 3. 管理员权限
	if !windowsca.IsAdmin() {
		fmt.Println("需要管理员权限，正在请求 UAC 授权...")
		if err := windowsca.ElevateAndExit(); err != nil {
			fail("%v", err)
		}
		return
	}

	// 4. 精确删除（按完整 SHA1 指纹）
	if err := windowsca.RemoveFromRootStore(sha1FP); err != nil {
		fail("%v", err)
	}

	// 5. 删除后复核
	found, _, _ = windowsca.FindInRootStore(sha1FP)
	if found {
		fail("删除命令已执行，但指纹 %s 仍在根证书存储中，请手动检查 certmgr.msc", sha1FP)
	}
	fmt.Printf("卸载成功: 公司 CA（指纹 %s）已从根证书存储移除\n", sha1FP)
}

// parseEmbeddedCA 解析内嵌证书并校验其 CA 属性。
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
		return nil, fmt.Errorf("内嵌证书不是 CA 证书，拒绝操作")
	}
	return cert, nil
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", args...)
	os.Exit(1)
}
