package api

import (
	"strings"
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

// TestUploadTypeFilter 上传类字段过滤子句与字段注册表一致。
func TestUploadTypeFilter(t *testing.T) {
	filter, args := uploadTypeFilter()
	want := []string{"image", "video", "audio", "document", "archive"}
	if len(args) != len(want) {
		t.Fatalf("参数个数 %d, want %d", len(args), len(want))
	}
	for i, c := range want {
		if args[i] != c {
			t.Errorf("args[%d] = %v, want %s", i, args[i], c)
		}
		// 与字段注册表交叉验证：这些 code 必须真实存在且为上传类
		def, ok := fields.Get(c)
		if !ok || def.UploadKind() == "" {
			t.Errorf("code %s 不在注册表或非上传类", c)
		}
	}
	if !strings.Contains(filter, "field_type IN") {
		t.Errorf("过滤子句异常: %q", filter)
	}
}
