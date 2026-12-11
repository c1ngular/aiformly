package api

import (
	"testing"

	"github.com/c1ngular/aiformly/internal/fields"
)

// TestClampInt 维护动作参数钳制：未提供回默认、越界回边界、合法直通。
func TestClampInt(t *testing.T) {
	// 孤儿清扫小时数（min=1, max=8760, def=24）
	if got := clampInt(0, 1, 8760, 24); got != 24 {
		t.Errorf("hours=0: got %d, want 24", got)
	}
	if got := clampInt(-5, 1, 8760, 24); got != 1 {
		t.Errorf("hours=-5: got %d, want 1", got)
	}
	if got := clampInt(99999, 1, 8760, 24); got != 8760 {
		t.Errorf("hours=99999: got %d, want 8760", got)
	}
	if got := clampInt(48, 1, 8760, 24); got != 48 {
		t.Errorf("hours=48: got %d, want 48", got)
	}
	// 审计清理天数（min=30, max=36500, def=365）
	if got := clampInt(1, 30, 36500, 365); got != 30 {
		t.Errorf("days=1: got %d, want 30（防误清近 30 天审计）", got)
	}
	if got := clampInt(0, 30, 36500, 365); got != 365 {
		t.Errorf("days=0: got %d, want 365", got)
	}
	if got := clampInt(400, 30, 36500, 365); got != 400 {
		t.Errorf("days=400: got %d, want 400", got)
	}
}

// TestUploadIDsInValue 上传字段值（逗号分隔 id 串）解析：合法/混合垃圾/空值。
func TestUploadIDsInValue(t *testing.T) {
	ids := uploadIDsInValue("1, 2 ,3")
	if len(ids) != 3 || !ids[1] || !ids[2] || !ids[3] {
		t.Errorf("合法值解析错误: %v", ids)
	}
	ids = uploadIDsInValue("1,abc,-2,0,  ")
	if len(ids) != 1 || !ids[1] {
		t.Errorf("垃圾段应被忽略且保留合法 id: %v", ids)
	}
	if ids = uploadIDsInValue(""); len(ids) != 0 {
		t.Errorf("空值应为空集合: %v", ids)
	}
}

// TestUploadFieldTypesMatchMigration 上传类字段类型集合必须与迁移 0029
// 硬编码的回填清单一致（entry_upload_refs 的回填与维护都依赖它）：
// 注册表新增上传类类型时须同步迁移，否则存量引用会漏建。
func TestUploadFieldTypesMatchMigration(t *testing.T) {
	want := map[string]bool{"image": true, "video": true, "audio": true, "document": true, "archive": true}
	got := map[string]bool{}
	for _, def := range fields.Catalog() {
		if def.UploadKind() != "" {
			got[def.Code] = true
		}
	}
	for code := range want {
		if !got[code] {
			t.Errorf("注册表缺少迁移 0029 清单里的上传类类型 %s", code)
		}
	}
	for code := range got {
		if !want[code] {
			t.Errorf("注册表新增了上传类类型 %s：须同步迁移 0029 的回填清单", code)
		}
		def, ok := fields.Get(code)
		if !ok || def.UploadKind() == "" {
			t.Errorf("code %s 不在注册表或非上传类", code)
		}
	}
}
