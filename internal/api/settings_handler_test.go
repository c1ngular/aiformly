package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/settings"

	_ "modernc.org/sqlite"
)

// newSettingsFixture 建内存库（settings 表）并返回禁用审计的 handler。
func newSettingsFixture(t *testing.T) *Settings {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec(`CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	cfg := &config.Config{}
	return NewSettings(cfg, handle)
}

func putSettings(t *testing.T, h *Settings, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	return rec
}

// TestSettingsUpdateValid 合法写入后 GET 返回生效值；defaults 不受影响。
func TestSettingsUpdateValid(t *testing.T) {
	h := newSettingsFixture(t)

	rec := putSettings(t, h, `{"first_day_of_week":0,"backup_retention_days":7,"backup_interval_hours":6}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("合法写入应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp["first_day_of_week"] != float64(0) {
		t.Errorf("first_day_of_week = %v, want 0", resp["first_day_of_week"])
	}
	if resp["backup_retention_days"] != float64(7) {
		t.Errorf("backup_retention_days = %v, want 7", resp["backup_retention_days"])
	}
	if resp["backup_interval_hours"] != float64(6) {
		t.Errorf("backup_interval_hours = %v, want 6", resp["backup_interval_hours"])
	}
	if v := settings.FirstDayOfWeek(h.handle); v != 0 {
		t.Errorf("落库后 FirstDayOfWeek = %d, want 0", v)
	}
}

// TestSettingsUpdateResetNull 备份项传 null 恢复默认（删除设置行）。
func TestSettingsUpdateResetNull(t *testing.T) {
	h := newSettingsFixture(t)
	if err := settings.Set(h.handle, settings.KeyBackupRetentionDays, "7"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	rec := putSettings(t, h, `{"backup_retention_days":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("null 恢复默认应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	// cfg.RetentionDays 未配置（0）→ 生效值回落内置默认 30
	if resp["backup_retention_days"] != float64(30) {
		t.Errorf("恢复默认后 backup_retention_days = %v, want 30", resp["backup_retention_days"])
	}
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM settings WHERE key = ?`, settings.KeyBackupRetentionDays).Scan(&n); err != nil {
		t.Fatalf("查行数: %v", err)
	}
	if n != 0 {
		t.Errorf("null 后设置行应已删除，仍剩 %d 行", n)
	}
}

// TestSettingsUpdateInvalid 非法值 / 未知键 / first_day_of_week 越界均 400 且不落库。
func TestSettingsUpdateInvalid(t *testing.T) {
	h := newSettingsFixture(t)
	for name, body := range map[string]string{
		"周起始日越界":   `{"first_day_of_week":2}`,
		"保留天数零":    `{"backup_retention_days":0}`,
		"间隔小时负数":   `{"backup_interval_hours":-1}`,
		"未知键":      `{"no_such_key":1}`,
		"不可恢复默认的键": `{"first_day_of_week":null}`,
	} {
		rec := putSettings(t, h, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s 应 400，得到 %d", name, rec.Code)
		}
	}
	var n int
	if err := h.handle.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n); err != nil {
		t.Fatalf("查行数: %v", err)
	}
	if n != 0 {
		t.Errorf("全部非法请求不应落库，仍写入 %d 行", n)
	}
}

// TestSettingsGetDefaults 未写入任何备份设置时，GET 返回生效值=默认值。
func TestSettingsGetDefaults(t *testing.T) {
	h := newSettingsFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET 应 200，得到 %d", rec.Code)
	}
	var resp struct {
		BackupRetentionDays int `json:"backup_retention_days"`
		BackupIntervalHours int `json:"backup_interval_hours"`
		Defaults            struct {
			BackupRetentionDays int `json:"backup_retention_days"`
			BackupIntervalHours int `json:"backup_interval_hours"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.BackupRetentionDays != resp.Defaults.BackupRetentionDays {
		t.Errorf("未配置时生效保留天数 %d 应等于默认 %d",
			resp.BackupRetentionDays, resp.Defaults.BackupRetentionDays)
	}
	if resp.BackupIntervalHours != resp.Defaults.BackupIntervalHours {
		t.Errorf("未配置时生效间隔 %d 应等于默认 %d",
			resp.BackupIntervalHours, resp.Defaults.BackupIntervalHours)
	}
}
