package certificate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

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

// archiveExisting 将 dir 下已存在的指定文件移动到 dir/archive/<时间戳>/ 中，
// 返回归档目录；若无文件需要归档则返回空字符串。
func archiveExisting(dir string, names ...string) (string, error) {
	var moved []string
	for _, n := range names {
		if fileExists(filepath.Join(dir, n)) {
			moved = append(moved, n)
		}
	}
	if len(moved) == 0 {
		return "", nil
	}
	arch := filepath.Join(dir, "archive", time.Now().Format("20060102_150405"))
	if err := os.MkdirAll(arch, 0o755); err != nil {
		return "", fmt.Errorf("创建归档目录 %s: %w", arch, err)
	}
	for _, n := range moved {
		if err := os.Rename(filepath.Join(dir, n), filepath.Join(arch, n)); err != nil {
			return "", fmt.Errorf("归档 %s: %w", n, err)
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
