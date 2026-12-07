package api

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
)

// w2UploadRaw 以原始请求体调用 Upload（用于非 multipart 场景）。
func w2UploadRaw(h *LicenseHandler, contentType string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/license", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	h.Upload(rec, req)
	return rec
}

// w2BuildForm 组装 multipart 表单：file 为 nil 时只写普通字段（缺文件场景）。
func w2BuildForm(t *testing.T, file []byte) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if file != nil {
		fw, err := mw.CreateFormFile("file", "license.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(file); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := mw.WriteField("note", "no file here"); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), buf.Bytes()
}

// w2SignedEnvelope 构造合法签名的 license 信封（可自定义 claims 内容）。
func w2SignedEnvelope(t *testing.T, priv ed25519.PrivateKey, claims license.Claims) []byte {
	t.Helper()
	raw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, raw)
	env, err := json.Marshal(map[string]any{
		"claims":    json.RawMessage(raw),
		"signature": base64.StdEncoding.EncodeToString(sig),
	})
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// TestW2LicenseUploadBadRequests 上传校验：非 multipart 表单 / 缺 file 字段 /
// 空文件 / 超大文件 / 缺少到期时间 → 全部 400，且原授权不受影响（换牌失败保留旧牌）。
func TestW2LicenseUploadBadRequests(t *testing.T) {
	priv, mgr, _ := licenseTestEnv(t, time.Now().Add(365*24*time.Hour))
	h := NewLicense(mgr)
	old := licenseGet(t, h)

	// 非 multipart 表单
	if rec := w2UploadRaw(h, "application/json", []byte(`{"x":1}`)); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "请求格式错误") {
		t.Fatalf("非 multipart 应 400，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// multipart 缺 file 字段
	ct, body := w2BuildForm(t, nil)
	if rec := w2UploadRaw(h, ct, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少授权文件") {
		t.Fatalf("缺 file 字段应 400，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// 空文件
	ct, body = w2BuildForm(t, []byte{})
	if rec := w2UploadRaw(h, ct, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "授权文件读取失败或为空") {
		t.Fatalf("空文件应 400，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// 超过 1MiB
	ct, body = w2BuildForm(t, make([]byte, 1<<20+1))
	if rec := w2UploadRaw(h, ct, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "授权文件过大") {
		t.Fatalf("超限文件应 400，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// 签名合法但缺 expires → ErrMissingExpiry 400
	ct, body = w2BuildForm(t, w2SignedEnvelope(t, priv, license.Claims{
		ID: "LIC-NOEXP", Licensee: "测试", Tier: "pro", Seats: 5,
	}))
	if rec := w2UploadRaw(h, ct, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少到期时间") {
		t.Fatalf("缺 expires 应 400，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// 全部失败后：原授权保持 valid，claims 不变（Get 与上传前一致）
	after := licenseGet(t, h)
	if after["state"] != old["state"] || after["license_id"] != old["license_id"] {
		t.Errorf("上传失败后原授权应不变: old=%v after=%v", old, after)
	}
}
