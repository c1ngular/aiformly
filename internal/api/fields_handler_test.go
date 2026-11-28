package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/fields"
)

// TestCheckUploadSizeCap 上传类字段 config.max_size_mb ≤ 对应类别全局上限
// （字段保存时拒绝；非上传类型与未配置全局上限的类别放行）。
func TestCheckUploadSizeCap(t *testing.T) {
	cfg := &config.Config{}
	cfg.Security.Upload.MaxSizeMB = map[string]int{"document": 50}
	h := NewFields(cfg, nil)
	docDef, _ := fields.Get("document")
	textDef, _ := fields.Get("text")

	// 非上传类型：放行
	if w := rec(t); !h.checkUploadSizeCap(w, textDef, `{"max_length":200}`) || w.Body.Len() != 0 {
		t.Error("非上传类型应放行")
	}

	// document 恰在全局上限：放行
	if w := rec(t); !h.checkUploadSizeCap(w, docDef, `{"max_size_mb":50,"max_count":5}`) || w.Body.Len() != 0 {
		t.Error("字段上限 = 全局上限应放行")
	}

	// 超过全局上限：400 + 提示文案
	w := rec(t)
	if h.checkUploadSizeCap(w, docDef, `{"max_size_mb":51,"max_count":5}`) {
		t.Error("字段上限超过全局上限应拒绝")
	}
	if w.Code != 400 || !strings.Contains(w.Body.String(), "全局上限") {
		t.Errorf("拒绝响应 = %d %s, want 400 + 全局上限提示", w.Code, w.Body.String())
	}
}

// rec 干净的响应记录器（Code=0 表示尚未写入，即校验通过未触发响应）。
func rec(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return httptest.NewRecorder()
}
