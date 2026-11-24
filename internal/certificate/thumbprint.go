package certificate

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"strings"
)

// SHA256Fingerprint 返回证书 SHA256 指纹（大写、无分隔符）。
func SHA256Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// NormalizeThumbprint 规范化指纹：去除空格与冒号，转大写，便于比对。
func NormalizeThumbprint(s string) string {
	s = strings.NewReplacer(" ", "", ":", "").Replace(s)
	return strings.ToUpper(s)
}
