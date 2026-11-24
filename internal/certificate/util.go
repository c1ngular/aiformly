package certificate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReadCertificateFile 读取并解析 X.509 证书文件。
func ReadCertificateFile(path string) (*x509.Certificate, error) {
	return readCert(path)
}

// SHA1Thumbprint 返回证书的 SHA1 指纹（大写十六进制、无分隔符），
// 与 Windows certutil / certmgr.msc 显示格式一致。
func SHA1Thumbprint(cert *x509.Certificate) string {
	sum := sha1.Sum(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// writeFilePEM 将 DER 数据以 PEM 格式写入指定路径。
func writeFilePEM(path, typ string, der []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("写入 %s: %w", path, err)
	}
	defer f.Close()
	return pem.Encode(f, &pem.Block{Type: typ, Bytes: der})
}

// readPEM 读取并校验 PEM 块类型。
func readPEM(path, typ string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%s: 无效 PEM 文件", path)
	}
	if block.Type != typ {
		return nil, fmt.Errorf("%s: PEM 类型为 %s，期望 %s", path, block.Type, typ)
	}
	return block.Bytes, nil
}

func readCert(path string) (*x509.Certificate, error) {
	der, err := readPEM(path, "CERTIFICATE")
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("%s: 解析证书失败: %w", path, err)
	}
	return cert, nil
}

func readRSAKey(path string) (*rsa.PrivateKey, error) {
	der, err := readPEM(path, "RSA PRIVATE KEY")
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS1PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("%s: 解析私钥失败: %w", path, err)
	}
	return key, nil
}

// fileExists 判断文件是否存在。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// archiveFiles 将已存在的文件移动到 <首个文件所在目录>/archive/<时间戳>/ 中，
// 返回归档目录；若无文件需要归档则返回空字符串。
func archiveFiles(paths ...string) (string, error) {
	var existing []string
	for _, p := range paths {
		if fileExists(p) {
			existing = append(existing, p)
		}
	}
	if len(existing) == 0 {
		return "", nil
	}
	arch := filepath.Join(filepath.Dir(existing[0]), "archive", time.Now().Format("20060102_150405"))
	if err := os.MkdirAll(arch, 0o755); err != nil {
		return "", fmt.Errorf("创建归档目录 %s: %w", arch, err)
	}
	for _, p := range existing {
		if err := os.Rename(p, filepath.Join(arch, filepath.Base(p))); err != nil {
			return "", fmt.Errorf("归档 %s: %w", p, err)
		}
	}
	return arch, nil
}

// randomSerial 生成 128 位随机序列号。
func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("生成序列号: %w", err)
	}
	return serial, nil
}
