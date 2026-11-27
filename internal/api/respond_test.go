package api

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestDecodeStrict JSON 解码：未知字段拒绝、合法载荷通过、坏 JSON 报错。
func TestDecodeStrict(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"a"}`))
	var p payload
	if err := Decode(r, &p); err != nil || p.Name != "a" {
		t.Fatalf("合法载荷应通过: err=%v p=%+v", err, p)
	}

	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"a","extra":1}`))
	if err := Decode(r, &p); err == nil {
		t.Fatal("未知字段应被拒绝（DisallowUnknownFields）")
	}

	r = httptest.NewRequest("POST", "/", strings.NewReader(`{bad json`))
	if err := Decode(r, &p); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
}

// TestPathID 路径参数解析：合法/负数/非数字。
func TestPathID(t *testing.T) {
	r := httptest.NewRequest("GET", "/x/42", nil)
	r.SetPathValue("id", "42")
	if id, err := pathID(r); err != nil || id != 42 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	r = httptest.NewRequest("GET", "/x/-1", nil)
	r.SetPathValue("id", "-1")
	if id, err := pathID(r); err != nil || id != -1 {
		t.Fatalf("负数按 ParseInt 语义可解析（下游查询无行返回 404）: id=%d err=%v", id, err)
	}
	r = httptest.NewRequest("GET", "/x/abc", nil)
	r.SetPathValue("id", "abc")
	if _, err := pathID(r); err == nil {
		t.Fatal("非数字 ID 应报错")
	}
}

// TestCheckPasswordMinLen 按字符数（rune）校验：ASCII 与中文一致计位。
func TestCheckPasswordMinLen(t *testing.T) {
	if err := checkPasswordMinLen("12345", 6); err == nil {
		t.Error("5 位应不达标")
	}
	if err := checkPasswordMinLen("123456", 6); err != nil {
		t.Errorf("6 位应达标: %v", err)
	}
	// 5 个汉字 = 5 字符，不达标（按字节是 15，若按字节会误判达标）
	if err := checkPasswordMinLen("一二三四五", 6); err == nil {
		t.Error("多字符密码应按字符数校验")
	}
	if err := checkPasswordMinLen("一二三四五六", 6); err != nil {
		t.Errorf("6 个汉字应达标: %v", err)
	}
	if err := checkPasswordMinLen("", 6); err == nil {
		t.Error("空密码应不达标")
	}
}

// TestIsUniqueViolation UNIQUE 冲突判定。
func TestIsUniqueViolation(t *testing.T) {
	if isUniqueViolation(nil) {
		t.Error("nil 不应判定为冲突")
	}
	if !isUniqueViolation(errors.New("UNIQUE constraint failed: users.username")) {
		t.Error("UNIQUE 文本应判定为冲突")
	}
	if isUniqueViolation(errors.New("database is locked")) {
		t.Error("其他错误不应误判")
	}
}

// TestBoolToIntBoolToInt 布尔转整数。
func TestBoolToInt(t *testing.T) {
	if boolToInt(true) != 1 || boolToInt(false) != 0 {
		t.Error("boolToInt 语义错误")
	}
}
