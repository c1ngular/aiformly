package fields

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// testDB 建内存库并写入最小引用数据（选项/用户/上传）。
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	script := `
CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT);
CREATE TABLE option_sets (id INTEGER PRIMARY KEY);
CREATE TABLE options (id INTEGER PRIMARY KEY, option_set_id INTEGER, value TEXT, enabled INTEGER);
CREATE TABLE uploads (id INTEGER PRIMARY KEY, kind TEXT);
INSERT INTO users (id, username) VALUES (1, 'alice'), (2, 'bob');
INSERT INTO option_sets (id) VALUES (10);
INSERT INTO options (option_set_id, value, enabled) VALUES (10, 'day', 1), (10, 'night', 0), (10, 'evening', 1);
INSERT INTO uploads (id, kind) VALUES (100, 'image'), (101, 'video');
`
	if _, err := handle.Exec(script); err != nil {
		t.Fatal(err)
	}
	return handle
}

func idp(n int64) *int64 { return &n }

func TestValidateValueFullSelect(t *testing.T) {
	handle := testDB(t)
	ref := FieldRef{FieldType: "select", OptionSetID: idp(10)}

	if err := ValidateValueFull(handle, ref, "day"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateValueFull(handle, ref, "night"); err == nil {
		t.Fatal("停用选项 night 应拒绝")
	}
	if err := ValidateValueFull(handle, ref, "unknown"); err == nil {
		t.Fatal("未知选项应拒绝")
	}
	refNoSet := FieldRef{FieldType: "select"}
	if err := ValidateValueFull(handle, refNoSet, "day"); err == nil {
		t.Fatal("未关联选项集应拒绝")
	}
}

func TestValidateValueFullMultiselect(t *testing.T) {
	handle := testDB(t)
	ref := FieldRef{FieldType: "multiselect", OptionSetID: idp(10)}
	if err := ValidateValueFull(handle, ref, "day,evening"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateValueFull(handle, ref, "day,night"); err == nil {
		t.Fatal("含停用选项应拒绝")
	}
}

func TestValidateValueFullUser(t *testing.T) {
	handle := testDB(t)
	ref := FieldRef{FieldType: "user", Config: `{"multiple":1}`}
	if err := ValidateValueFull(handle, ref, "1,2"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateValueFull(handle, ref, "1,999"); err == nil {
		t.Fatal("不存在的用户应拒绝")
	}
}

func TestValidateValueFullUpload(t *testing.T) {
	handle := testDB(t)
	ref := FieldRef{FieldType: "image", Config: `{"max_count":5,"max_size_mb":5}`}
	if err := ValidateValueFull(handle, ref, "100"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateValueFull(handle, ref, "101"); err == nil {
		t.Fatal("kind 不匹配（video id 用在 image 字段）应拒绝")
	}
	if err := ValidateValueFull(handle, ref, "100,999"); err == nil {
		t.Fatal("不存在的 upload id 应拒绝")
	}
}

func TestValidateValueFullUnknownType(t *testing.T) {
	handle := testDB(t)
	if err := ValidateValueFull(handle, FieldRef{FieldType: "nope"}, "x"); err == nil {
		t.Fatal("未注册类型应拒绝")
	}
}
