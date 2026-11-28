package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 测试签名密钥对：每个用例就地生成，绝不使用真实 vendor key。
func genKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成测试密钥: %v", err)
	}
	return priv
}

// writeLicense 用指定私钥签发 claims 并写入临时 license 文件，返回路径。
func writeLicense(t *testing.T, priv ed25519.PrivateKey, claims Claims) string {
	t.Helper()
	data, err := SignFile(priv, claims)
	if err != nil {
		t.Fatalf("签发 license: %v", err)
	}
	path := filepath.Join(t.TempDir(), "license.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("写入 license 文件: %v", err)
	}
	return path
}

func baseClaims(expires time.Time) Claims {
	return Claims{ID: "LIC-TEST-001", Licensee: "测试客户", Tier: "pro", Seats: 50, Expires: expires}
}

// mustPub 提取私钥对应公钥。
func mustPub(t *testing.T, priv ed25519.PrivateKey) ed25519.PublicKey {
	t.Helper()
	return priv.Public().(ed25519.PublicKey)
}

func TestVerifyValid(t *testing.T) {
	priv := genKey(t)
	expires := time.Now().Add(365 * 24 * time.Hour)
	path := writeLicense(t, priv, baseClaims(expires))

	claims, err := ReadFile(mustPub(t, priv), path)
	if err != nil {
		t.Fatalf("验签应通过: %v", err)
	}
	if claims.ID != "LIC-TEST-001" || claims.Licensee != "测试客户" || claims.Tier != "pro" || claims.Seats != 50 {
		t.Errorf("claims 内容不符: %+v", claims)
	}
	if !claims.Expires.Equal(expires) {
		t.Errorf("expires 不符: got %v want %v", claims.Expires, expires)
	}
}

func TestVerifyTampered(t *testing.T) {
	priv := genKey(t)
	other := genKey(t)
	expires := time.Now().Add(365 * 24 * time.Hour)

	t.Run("篡改claims内容", func(t *testing.T) {
		path := writeLicense(t, priv, baseClaims(expires))
		data, _ := os.ReadFile(path)
		var env map[string]any
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("解析信封: %v", err)
		}
		env["claims"].(map[string]any)["seats"] = 99999 // 提权篡改
		tampered, _ := json.Marshal(env)
		tmp := filepath.Join(t.TempDir(), "license.json")
		if err := os.WriteFile(tmp, tampered, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(mustPub(t, priv), tampered); !errors.Is(err, ErrBadSignature) {
			t.Errorf("篡改 claims 应报 ErrBadSignature, got %v", err)
		}
	})

	t.Run("公钥不匹配", func(t *testing.T) {
		path := writeLicense(t, priv, baseClaims(expires))
		if _, err := ReadFile(mustPub(t, other), path); !errors.Is(err, ErrBadSignature) {
			t.Errorf("换钥验签应报 ErrBadSignature, got %v", err)
		}
	})
}

func TestVerifyMalformed(t *testing.T) {
	priv := genKey(t)
	pub := mustPub(t, priv)

	cases := []struct {
		name string
		data []byte
		want error
	}{
		{"非JSON", []byte("not json"), ErrMalformed},
		{"缺signature", []byte(`{"claims":{"id":"x"}}`), ErrMalformed},
		{"缺claims", []byte(`{"signature":"AAAA"}`), ErrMalformed},
		{"signature非base64", []byte(`{"claims":{},"signature":"!!!"}`), ErrMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Verify(pub, c.data); !errors.Is(err, c.want) {
				t.Errorf("want %v, got %v", c.want, err)
			}
		})
	}

	t.Run("claims缺expires", func(t *testing.T) {
		raw, err := json.Marshal(map[string]any{"id": "x"}) // 无 expires，签名合法
		if err != nil {
			t.Fatal(err)
		}
		env := envelope{Claims: raw, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw))}
		data, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(pub, data); !errors.Is(err, ErrMissingExpiry) {
			t.Errorf("claims 缺 expires 应报 ErrMissingExpiry, got %v", err)
		}
	})

	t.Run("expires缺零值", func(t *testing.T) {
		data, err := SignFile(priv, Claims{ID: "x"})
		if !errors.Is(err, ErrMissingExpiry) {
			t.Fatalf("签发缺 expires 应报 ErrMissingExpiry, got %v", err)
		}
		if data != nil {
			t.Errorf("签发失败不应产出文件内容")
		}
	})
}

func TestSignVerifyRoundTripDeterministic(t *testing.T) {
	priv := genKey(t)
	claims := baseClaims(time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC))

	sig1, err := SignFile(priv, claims)
	if err != nil {
		t.Fatal(err)
	}
	sig2, err := SignFile(priv, claims)
	if err != nil {
		t.Fatal(err)
	}
	if string(sig1) != string(sig2) {
		t.Errorf("同 claims 重复签发应逐字节一致（键序确定）")
	}
	got, err := Verify(mustPub(t, priv), sig1)
	if err != nil {
		t.Fatalf("round trip 验签: %v", err)
	}
	if got.Licensee != claims.Licensee || !got.Expires.Equal(claims.Expires) {
		t.Errorf("round trip 内容不符: %+v", got)
	}
}

// Manager 状态机：时间注入，覆盖 valid/grace/expired/disabled/缺失/坏文件路径。
func TestManagerStates(t *testing.T) {
	priv := genKey(t)
	pub := mustPub(t, priv)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }

	t.Run("disabled_未配置路径", func(t *testing.T) {
		m := NewManager(pub, "", nowFn)
		if err := m.Reload(); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		if got := m.State(); got != StateDisabled {
			t.Errorf("want disabled, got %s", got)
		}
	})

	t.Run("valid到grace到expired按时间动态推导", func(t *testing.T) {
		expires := now.Add(10 * 24 * time.Hour)
		path := writeLicense(t, priv, baseClaims(expires))
		m := NewManager(pub, path, nowFn)
		if err := m.Reload(); err != nil {
			t.Fatalf("Reload: %v", err)
		}

		if got := m.State(); got != StateValid {
			t.Errorf("未到期应 valid, got %s", got)
		}
		now = expires.Add(-time.Second)
		if got := m.State(); got != StateValid {
			t.Errorf("到期前一秒应仍 valid, got %s", got)
		}
		now = expires.Add(time.Second)
		if got := m.State(); got != StateGrace {
			t.Errorf("过期一秒应 grace, got %s", got)
		}
		now = expires.Add(GracePeriod - time.Second)
		if got := m.State(); got != StateGrace {
			t.Errorf("宽限期末尾应 grace, got %s", got)
		}
		now = expires.Add(GracePeriod + time.Second)
		if got := m.State(); got != StateExpired {
			t.Errorf("宽限期满应 expired, got %s", got)
		}
		// 时间推进不改变 claims 内容
		if c := m.Claims(); c == nil || c.ID != "LIC-TEST-001" {
			t.Errorf("expired 后 claims 不应丢失: %+v", c)
		}
	})

	t.Run("文件缺失按expired不视为启动故障", func(t *testing.T) {
		m := NewManager(pub, filepath.Join(t.TempDir(), "absent.json"), nowFn)
		if err := m.Reload(); err != nil {
			t.Fatalf("缺失文件 Reload 不应返回错误: %v", err)
		}
		if got := m.State(); got != StateExpired {
			t.Errorf("want expired, got %s", got)
		}
		if m.ReadError() == nil {
			t.Errorf("缺失文件应记录诊断错误")
		}
	})

	t.Run("坏文件保留上次有效claims不降级", func(t *testing.T) {
		expires := now.Add(10 * 24 * time.Hour)
		path := writeLicense(t, priv, baseClaims(expires))
		m := NewManager(pub, path, nowFn)
		if err := m.Reload(); err != nil {
			t.Fatalf("首次 Reload: %v", err)
		}

		// 覆盖为篡改内容
		if err := os.WriteFile(path, []byte(`{"claims":{},"signature":"AAAA"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Reload(); !errors.Is(err, ErrBadSignature) {
			t.Fatalf("坏文件应返回验签错误, got %v", err)
		}
		if got := m.State(); got != StateValid {
			t.Errorf("验签失败应保留上次有效授权, got %s", got)
		}

		// 文件被删：降级为 expired（防绕过）
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := m.Reload(); err != nil {
			t.Fatalf("文件删除 Reload 不应报错: %v", err)
		}
		if got := m.State(); got != StateExpired {
			t.Errorf("文件删除后应 expired, got %s", got)
		}
	})

	t.Run("续期热更新", func(t *testing.T) {
		expires := now.Add(-GracePeriod - 24*time.Hour) // 已深度过期
		path := writeLicense(t, priv, baseClaims(expires))
		m := NewManager(pub, path, nowFn)
		if err := m.Reload(); err != nil {
			t.Fatal(err)
		}
		if got := m.State(); got != StateExpired {
			t.Fatalf("初始应 expired, got %s", got)
		}

		newPath := writeLicense(t, priv, baseClaims(now.Add(365*24*time.Hour)))
		data, _ := os.ReadFile(newPath)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Reload(); err != nil {
			t.Fatalf("续期 Reload: %v", err)
		}
		if got := m.State(); got != StateValid {
			t.Errorf("续期后应 valid, got %s", got)
		}
	})
}

func TestEmbeddedPublicKey(t *testing.T) {
	pub, err := EmbeddedPublicKey()
	if err != nil {
		t.Fatalf("内嵌公钥解析: %v", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		t.Errorf("公钥尺寸异常: %d", len(pub))
	}
}
