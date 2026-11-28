package middleware

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
)

func testSign(t *testing.T, priv ed25519.PrivateKey, claims license.Claims) string {
	t.Helper()
	data, err := license.SignFile(priv, claims)
	if err != nil {
		t.Fatalf("签发: %v", err)
	}
	path := filepath.Join(t.TempDir(), "license.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func roTestManager(t *testing.T) (ed25519.PrivateKey, func(expires time.Time) *license.Manager) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	return priv, func(expires time.Time) *license.Manager {
		path := testSign(t, priv, license.Claims{ID: "LIC-T", Licensee: "测试", Tier: "pro", Expires: expires})
		m := license.NewManager(pub, path, nil)
		if err := m.Reload(); err != nil {
			t.Fatalf("加载: %v", err)
		}
		return m
	}
}

func runRO(t *testing.T, mgr *license.Manager, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	h := Chain(next, ReadOnly(mgr))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestReadOnlyGuard(t *testing.T) {
	priv, mk := roTestManager(t)
	future := time.Now().Add(365 * 24 * time.Hour)
	past := time.Now().Add(-license.GracePeriod - 24*time.Hour)

	t.Run("valid_写方法放行", func(t *testing.T) {
		m := mk(future)
		if got := runRO(t, m, http.MethodPost, "/api/entries"); got.Code != http.StatusOK {
			t.Errorf("valid 态 POST 应放行, got %d", got.Code)
		}
	})

	t.Run("expired_写方法拦截且错误码可识别", func(t *testing.T) {
		m := mk(past)
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			rec := runRO(t, m, method, "/api/entries")
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s 应 403, got %d", method, rec.Code)
				continue
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("响应体解析: %v", err)
			}
			if body["error"] != "license_expired_readonly" || body["message"] == "" {
				t.Errorf("错误体不符: %v", body)
			}
		}
		if rec := runRO(t, m, http.MethodGet, "/api/entries"); rec.Code != http.StatusOK {
			t.Errorf("expired 态 GET 应放行, got %d", rec.Code)
		}
	})

	t.Run("expired_豁免端点放行", func(t *testing.T) {
		m := mk(past)
		for _, path := range []string{"/api/license", "/api/auth/logout"} {
			if rec := runRO(t, m, http.MethodPost, path); rec.Code != http.StatusOK {
				t.Errorf("豁免端点 %s 应放行, got %d", path, rec.Code)
			}
		}
	})

	t.Run("disabled_全放行", func(t *testing.T) {
		m := license.NewManager(nil, "", nil)
		if rec := runRO(t, m, http.MethodPost, "/api/anything"); rec.Code != http.StatusOK {
			t.Errorf("disabled 态 POST 应放行, got %d", rec.Code)
		}
	})

	t.Run("grace_写方法放行", func(t *testing.T) {
		m := mk(time.Now().Add(-time.Hour)) // 过期 1 小时，仍在宽限期内
		if got := runRO(t, m, http.MethodPost, "/api/entries"); got.Code != http.StatusOK {
			t.Errorf("grace 态 POST 应放行, got %d", got.Code)
		}
	})

	t.Run("签名密钥一致性", func(t *testing.T) {
		// 同一 Manager 公钥签发的文件可正常加载（防测试本身用错钥）
		path := testSign(t, priv, license.Claims{ID: "LIC-T2", Expires: future})
		m := license.NewManager(priv.Public().(ed25519.PublicKey), path, nil)
		if err := m.Reload(); err != nil {
			t.Fatalf("加载: %v", err)
		}
	})
}
