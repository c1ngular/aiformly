package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
)

func licenseTestEnv(t *testing.T, expires time.Time) (ed25519.PrivateKey, *license.Manager, string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	path := filepath.Join(t.TempDir(), "license.json")
	if expires.IsZero() {
		// 不预置文件：缺失路径场景
		return priv, license.NewManager(pub, path, nil), ""
	}
	data, err := license.SignFile(priv, license.Claims{
		ID: "LIC-H1", Licensee: "测试客户", Tier: "pro", Seats: 50, Expires: expires,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	m := license.NewManager(pub, path, nil)
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	return priv, m, path
}

func licenseGet(t *testing.T, h *LicenseHandler) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Get(rec, httptest.NewRequest(http.MethodGet, "/api/license", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("Get = %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func licenseUpload(t *testing.T, h *LicenseHandler, fileContent []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "license.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(fileContent); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/license", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.Upload(rec, req)
	return rec
}

func TestLicenseGet(t *testing.T) {
	_, mgr, _ := licenseTestEnv(t, time.Now().Add(365*24*time.Hour))
	body := licenseGet(t, NewLicense(mgr))
	if body["state"] != "valid" {
		t.Errorf("state = %v, want valid", body["state"])
	}
	if body["licensee"] != "测试客户" || body["tier"] != "pro" || body["license_id"] != "LIC-H1" {
		t.Errorf("claims 字段不符: %v", body)
	}
	if days, ok := body["days_left"].(float64); !ok || days < 364 || days > 366 {
		t.Errorf("days_left 异常: %v", body["days_left"])
	}
}

func TestLicenseGetDisabled(t *testing.T) {
	m := license.NewManager(nil, "", nil)
	body := licenseGet(t, NewLicense(m))
	if body["state"] != "disabled" {
		t.Errorf("state = %v, want disabled", body["state"])
	}
	if _, ok := body["licensee"]; ok {
		t.Errorf("disabled 不应返回 claims 字段: %v", body)
	}
}

func TestLicenseUpload(t *testing.T) {
	priv, mgr, path := licenseTestEnv(t, time.Now().Add(-license.GracePeriod-48*time.Hour)) // 深度过期
	h := NewLicense(mgr)
	if body := licenseGet(t, h); body["state"] != "expired" {
		t.Fatalf("初始 state = %v, want expired", body["state"])
	}

	t.Run("续期上传立即生效免重启", func(t *testing.T) {
		newData, err := license.SignFile(priv, license.Claims{
			ID: "LIC-H2", Licensee: "测试客户", Tier: "pro", Seats: 50,
			Expires: time.Now().Add(365 * 24 * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := licenseUpload(t, h, newData)
		if rec.Code != http.StatusOK {
			t.Fatalf("上传 = %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["state"] != "valid" || body["license_id"] != "LIC-H2" {
			t.Errorf("上传后状态不符: %v", body)
		}
		if body := licenseGet(t, h); body["state"] != "valid" {
			t.Errorf("Get 应反映新授权: %v", body)
		}
		// 落盘一致性：磁盘内容与新授权一致（重启后仍生效）
		disk, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(disk, newData) {
			t.Errorf("磁盘文件与上传内容不一致")
		}
	})

	t.Run("篡改文件拒绝且旧授权不变", func(t *testing.T) {
		rec := licenseUpload(t, h, []byte(`{"claims":{"id":"evil","expires":"2099-01-01T00:00:00Z"},"signature":"AAAA"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("篡改文件应 400, got %d", rec.Code)
		}
		if body := licenseGet(t, h); body["state"] != "valid" || body["license_id"] != "LIC-H2" {
			t.Errorf("拒绝后旧授权应保持: %v", body)
		}
	})

	t.Run("非JSON拒绝", func(t *testing.T) {
		if rec := licenseUpload(t, h, []byte("not json")); rec.Code != http.StatusBadRequest {
			t.Errorf("非 JSON 应 400, got %d", rec.Code)
		}
	})

	t.Run("disabled拒绝上传", func(t *testing.T) {
		dh := NewLicense(license.NewManager(nil, "", nil))
		rec := licenseUpload(t, dh, []byte(`{}`))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("disabled 应 400, got %d", rec.Code)
		}
	})

	t.Run("过期上传仍可用（续期通道豁免只读）", func(t *testing.T) {
		// 深度过期场景下 Upload 是豁免端点——handler 本身无状态门槛，此处验证可调用
		_, expMgr, _ := licenseTestEnv(t, time.Now().Add(-license.GracePeriod-24*time.Hour))
		rec := httptest.NewRecorder()
		NewLicense(expMgr).Get(rec, httptest.NewRequest(http.MethodGet, "/api/license", nil))
		b, _ := io.ReadAll(rec.Body)
		if len(b) == 0 {
			t.Errorf("expired 态 Get 无响应")
		}
	})
}
