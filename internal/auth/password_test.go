package auth

import (
	"strings"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func testHashCfg() config.PasswordHashConfig {
	return config.PasswordHashConfig{
		Algorithm: "argon2id", MemoryKiB: 8, Iterations: 1, Parallelism: 1,
		SaltLength: 16, KeyLength: 32,
	}
}

// TestHashVerifyRoundtrip 哈希后可验证通过，错误密码验证失败。
func TestHashVerifyRoundtrip(t *testing.T) {
	hash, err := HashPassword("s3cret-密码", testHashCfg())
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if ok, err := VerifyPassword("s3cret-密码", hash); err != nil || !ok {
		t.Fatalf("正确密码应验证通过: ok=%v err=%v", ok, err)
	}
	if ok, _ := VerifyPassword("wrong", hash); ok {
		t.Fatal("错误密码不应验证通过")
	}
}

// TestHashPHCFormat 输出为 PHC 格式且参数与配置一致；同密码两次哈希结果不同（随机盐）。
func TestHashPHCFormat(t *testing.T) {
	cfg := testHashCfg()
	hash, err := HashPassword("pw", cfg)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	parts := strings.Split(hash, "$")
	// 形如 $argon2id$v=19$m=8,t=1,p=1$<salt>$<hash>
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] == "" {
		t.Fatalf("PHC 格式异常: %q", hash)
	}
	if !strings.Contains(parts[3], "m=8") || !strings.Contains(parts[3], "t=1") || !strings.Contains(parts[3], "p=1") {
		t.Errorf("参数段应含配置值: %q", parts[3])
	}
	other, _ := HashPassword("pw", cfg)
	if other == hash {
		t.Error("同密码两次哈希应不同（随机盐）")
	}
}

// TestVerifyMalformed 非法哈希串返回错误而非 panic。
func TestVerifyMalformed(t *testing.T) {
	bad := []string{
		"",
		"argon2id",
		"$argon2id$v=19$m=1,t=1,p=1$",
		"$bcrypt$v=19$m=1,t=1,p=1$abc$def",
		"$argon2id$v=19$badparams$abc$def",
		"$argon2id$v=19$m=1,t=1,p=1$!!!not-base64!!!$def",
		"$argon2id$v=19$m=1,t=1,p=1$abc$!!!not-base64!!!",
	}
	for _, s := range bad {
		if _, err := VerifyPassword("pw", s); err == nil {
			t.Errorf("非法哈希应返回错误: %q", s)
		}
	}
}

// TestRandomPassword 长度符合 base64url 预期、无填充符、两次生成不同。
func TestRandomPassword(t *testing.T) {
	p1, err := RandomPassword(12)
	if err != nil {
		t.Fatalf("RandomPassword: %v", err)
	}
	// 12 字节 → base64url 16 字符（无填充）
	if len(p1) != 16 {
		t.Errorf("随机密码长度异常: %q (len=%d)", p1, len(p1))
	}
	if strings.ContainsAny(p1, "+/=") {
		t.Errorf("应为 base64url 字符集且无填充: %q", p1)
	}
	p2, _ := RandomPassword(12)
	if p1 == p2 {
		t.Error("两次生成不应相同")
	}
}

// TestTokenHashAndCSRF TokenHash 确定性十六进制；CSRF 常数时间比较语义正确。
func TestTokenHashAndCSRF(t *testing.T) {
	h1 := TokenHash("token-a")
	h2 := TokenHash("token-a")
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("TokenHash 应为 64 位十六进制且确定: %q", h1)
	}
	if TokenHash("token-a") == TokenHash("token-b") {
		t.Error("不同 token 哈希不应相同")
	}
	if !CSRFTokenEqual("abc", "abc") || CSRFTokenEqual("abc", "abd") {
		t.Error("CSRFTokenEqual 比较语义错误")
	}
	if CSRFTokenEqual("abc", "") {
		t.Error("空 token 不应与任意值相等")
	}
	tok, err := NewCSRFToken()
	if err != nil || len(tok) == 0 {
		t.Fatalf("NewCSRFToken: %v", err)
	}
}
