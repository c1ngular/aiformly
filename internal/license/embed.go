package license

import (
	"crypto/ed25519"
	_ "embed"
)

// 公钥编译进二进制：验签不依赖外部文件，私钥永不下发（docs/license_design.md §2）。
// 公钥非敏感材料，随仓库分发；换钥 = 重新签发全部授权 + 重建二进制（频次极低）。
//
//go:embed pubkey.pem
var embeddedPubKeyPEM []byte

// EmbeddedPublicKey 返回编译期内嵌的 Ed25519 验签公钥。
func EmbeddedPublicKey() (ed25519.PublicKey, error) {
	return ParsePublicKey(embeddedPubKeyPEM)
}
