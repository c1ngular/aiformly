package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newUpCDB 建内存库并全量迁移，预置附件访问控制场景：
//   - 用户 1 alice（admin）、2 bob（normal）；
//   - 类型 1（normal view=all 种子缺省）、类型 2（normal view=deny）；
//   - 类型 1 字段 f10（image）；
//   - 上传 u1（alice，被 e1 引用）、u2（bob 本人）、u3（alice，无任何引用）、
//     u4（alice，仅被 deny 类型记录 e2 引用）；u5-u7（bob，落盘名/原始名/mime 异常形态）。
func newUpCDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(1, 'alice', 'x', '阿花', 'admin'), (2, 'bob', 'x', '阿伟', 'normal')`,
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(1, 'demo', '示例类型', 1, ''),
			(2, 'locked', '受限类型', 1, '{"permissions":{"normal":{"view":"deny"}}}')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES
			(10, 1, 'photo', '照片', 'image')`,
		`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by) VALUES
			(1, 'ref1.png', '被引用.png', 'image/png', 10, 'image', 1),
			(2, 'own2.png', '本人的.png', 'image/png', 10, 'image', 2),
			(3, 'orphan3.png', '孤儿.png', 'image/png', 10, 'image', 1),
			(4, 'deny4.png', '受限引用.png', 'image/png', 10, 'image', 1),
			(5, '../evil.png', '穿越名.png', 'image/png', 10, 'image', 2),
			(6, 'noext', '未知类型.bin', '', 10, 'image', 2),
			(7, 'noname7.png', '', 'image/png', 10, 'image', 2)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES
			(1, 1, 1, 1), (2, 2, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 10, '1'), (2, 10, '4')`,
		// 附件引用表与 entry_values 同步（生产由 entries 创建/更新同事务维护）
		`INSERT INTO entry_upload_refs (upload_id, entry_id, field_id) VALUES
			(1, 1, 10), (4, 2, 10)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newUpCGet 以指定用户身份调用 Uploads.Content。
func newUpCGet(t *testing.T, h *Uploads, u *middleware.User, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/uploads/"+id+"/content", nil)
	req.SetPathValue("id", id)
	req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	rec := httptest.NewRecorder()
	h.Content(rec, req)
	return rec
}

// TestUpContentScope 附件下载按「上传者本人 OR 可见引用记录」收口：
func TestUpContentScope(t *testing.T) {
	handle := newUpCDB(t)
	cfg := newSUploadsCfg(t)
	if err := os.MkdirAll(cfg.Security.Upload.Dir, 0o750); err != nil {
		t.Fatalf("建上传目录: %v", err)
	}
	for _, name := range []string{"ref1.png", "own2.png", "orphan3.png", "deny4.png", "noext", "noname7.png"} {
		if err := os.WriteFile(filepath.Join(cfg.Security.Upload.Dir, name), []byte("png"), 0o600); err != nil {
			t.Fatalf("写落盘文件 %s: %v", name, err)
		}
	}
	h := NewUploads(cfg, handle, newMeManager(t, handle))
	bob := &middleware.User{ID: 2, Role: middleware.RoleNormal}
	alice := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	// 上传者本人下载自己的附件（无论是否被记录引用）→ 200
	if rec := newUpCGet(t, h, bob, "2"); rec.Code != http.StatusOK {
		t.Errorf("本人附件应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := newUpCGet(t, h, alice, "3"); rec.Code != http.StatusOK {
		t.Errorf("本人无引用附件应 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 他人附件且无任何引用记录 → 404（不泄漏存在性）
	if rec := newUpCGet(t, h, bob, "3"); rec.Code != http.StatusNotFound {
		t.Errorf("他人无引用附件应 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// 他人附件但存在对自己可见的引用记录（t1 view=all）→ 200
	if rec := newUpCGet(t, h, bob, "1"); rec.Code != http.StatusOK {
		t.Errorf("可见引用的他人附件应 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 引用记录位于 view=deny 类型 → 对 bob 不可见 → 404
	if rec := newUpCGet(t, h, bob, "4"); rec.Code != http.StatusNotFound {
		t.Errorf("deny 类型引用的附件应 404, got %d: %s", rec.Code, rec.Body.String())
	}
	// 同一附件对上传者 alice 本人仍 200（本人放行先于引用判定）
	if rec := newUpCGet(t, h, alice, "4"); rec.Code != http.StatusOK {
		t.Errorf("deny 引用附件对上传者应 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// stored_name 异常（路径穿越形态）：防御性校验拒绝 → 404
	if rec := newUpCGet(t, h, bob, "5"); rec.Code != http.StatusNotFound {
		t.Errorf("穿越落盘名应 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// mime 为空：按扩展名兜底；无扩展名再兜底 application/octet-stream
	r6 := newUpCGet(t, h, bob, "6")
	if r6.Code != http.StatusOK {
		t.Fatalf("空 mime 应 200, got %d: %s", r6.Code, r6.Body.String())
	}
	if ct := r6.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("无扩展名 Content-Type = %q, want application/octet-stream", ct)
	}

	// original_name 为空：Content-Disposition 回退落盘名
	r7 := newUpCGet(t, h, bob, "7")
	if r7.Code != http.StatusOK {
		t.Fatalf("空原始名应 200, got %d: %s", r7.Code, r7.Body.String())
	}
	if cd := r7.Header().Get("Content-Disposition"); !strings.Contains(cd, "noname7.png") {
		t.Errorf("空原始名应回退落盘名, got %q", cd)
	}
}

// TestUpContentAccessCheckError 附件访问校验失败（库连接不可用）诚实返回 500，
// 而非放行或当作不存在。
func TestUpContentAccessCheckError(t *testing.T) {
	handle := newUpCDB(t)
	h := NewUploads(newSUploadsCfg(t), handle, newMeManager(t, handle))
	if err := handle.Close(); err != nil {
		t.Fatalf("关闭库: %v", err)
	}
	rec := newUpCGet(t, h, &middleware.User{ID: 1, Role: middleware.RoleAdmin}, "1")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("校验失败应 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "校验附件权限失败") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
}
