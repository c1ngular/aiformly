// Package license 实现离线授权：Ed25519 签名的 license 文件解析、验签与状态机。
//
// 设计要点（docs/license_design.md）：
//   - 签名覆盖文件内 claims 原始字节，无重序列化歧义；
//   - 公钥编译进二进制（pubkey.pem），私钥永不下发；
//   - 权益字段全部在签名覆盖范围内，本地配置不可增权。
package license

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"time"
)

// 文件信封：claims 为签发时的原始 JSON 字节，signature 为其 Ed25519 签名（base64 标准编码）。
type envelope struct {
	Claims    json.RawMessage `json:"claims"`
	Signature string          `json:"signature"`
}

// Claims 授权权益。所有字段均在签名覆盖范围内；策略类参数（宽限期等）
// 刻意不在 claims 中，作为代码常量存在（见 manager.go）。
type Claims struct {
	// ID 授权编号（如 LIC-2026-004），用于对账与续期追踪。
	ID string `json:"id"`
	// Licensee 被授权方（客户组织名），展示于设置页授权卡片。
	Licensee string `json:"licensee"`
	// Tier 档位；档位→功能映射在代码中，不在配置里。
	Tier string `json:"tier"`
	// Seats 活跃用户数上限；0 = 不限。
	Seats int `json:"seats"`
	// Expires 到期时间（UTC RFC3339）。必填，缺零值拒绝签发/验证。
	Expires time.Time `json:"expires"`
}

var (
	// ErrBadSignature 签名与 claims 不匹配（篡改或密钥不符）。
	ErrBadSignature = errors.New("license 签名验证失败")
	// ErrMalformed 文件不是合法 JSON 信封或 claims 无法解析。
	ErrMalformed = errors.New("license 文件格式无效")
	// ErrMissingExpiry claims 缺少 expires。
	ErrMissingExpiry = errors.New("license 缺少 expires")
)

// ParsePublicKey 解析 PEM PKIX 公钥（内嵌公钥与 licensegen 公钥同源）。
func ParsePublicKey(pemBytes []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("%w: 公钥 PEM 无效", ErrMalformed)
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	key, ok := pub.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%w: 公钥不是 Ed25519 类型", ErrMalformed)
	}
	return key, nil
}

// Verify 验证 license 文件字节：验签 + 解析 claims。
// 验签基于文件内 claims 原始字节，任何篡改（含空白重排）都会失败。
func Verify(pub ed25519.PublicKey, data []byte) (*Claims, error) {
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if env.Claims == nil || env.Signature == "" {
		return nil, fmt.Errorf("%w: 缺少 claims 或 signature", ErrMalformed)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return nil, fmt.Errorf("%w: signature 非 base64 编码", ErrMalformed)
	}
	if !ed25519.Verify(pub, env.Claims, sig) {
		return nil, ErrBadSignature
	}
	var claims Claims
	if err := json.Unmarshal(env.Claims, &claims); err != nil {
		return nil, fmt.Errorf("%w: claims 解析失败: %v", ErrMalformed, err)
	}
	if claims.Expires.IsZero() {
		return nil, ErrMissingExpiry
	}
	if claims.Seats < 0 {
		return nil, fmt.Errorf("%w: seats 不能为负", ErrMalformed)
	}
	return &claims, nil
}

// SignFile 生成 license 文件字节（licensegen 签发侧使用；仅供应商私钥可调用）。
// claims 经 json.Marshal 序列化后签名，序列化字节原样嵌入 envelope，
// 保证验签时逐字节一致（Go struct 序列化键序确定）。
// 信封必须紧凑序列化：MarshalIndent 会对内嵌 claims 重新缩进，破坏逐字节一致性。
func SignFile(priv ed25519.PrivateKey, claims Claims) ([]byte, error) {
	if claims.Expires.IsZero() {
		return nil, ErrMissingExpiry
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return nil, fmt.Errorf("序列化 claims: %w", err)
	}
	sig := ed25519.Sign(priv, raw)
	env := envelope{Claims: raw, Signature: base64.StdEncoding.EncodeToString(sig)}
	out, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// ReadFile 读取并验签指定路径的 license 文件。文件缺失返回 os 包装错误，
// 由调用方区分"未配置/被删除"与"内容非法"。
func ReadFile(pub ed25519.PublicKey, path string) (*Claims, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Verify(pub, data)
}
