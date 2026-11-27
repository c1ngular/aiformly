package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func bigBody() *http.Request {
	return httptest.NewRequest("POST", "/", strings.NewReader("12345678901234567890")) // 20 字节
}

// TestBodyLimit 超限请求体读取报错（MaxBytesReader 语义），限内正常。
func TestBodyLimit(t *testing.T) {
	var c config.Config
	c.Limits.MaxRequestBodySize = 8

	var readErr error
	h := BodyLimit(&c)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	}))

	// 超限：20 字节 > 8
	runHandler(h, bigBody())
	if readErr == nil {
		t.Fatal("超限请求体读取应报错")
	}
	var maxErr *http.MaxBytesError
	if !errors.As(readErr, &maxErr) {
		t.Errorf("应为 MaxBytesError, got %T: %v", readErr, readErr)
	}

	// 限内：8 字节
	readErr = nil
	small := httptest.NewRequest("POST", "/", strings.NewReader("12345678"))
	runHandler(h, small)
	if readErr != nil {
		t.Errorf("限内请求体应完整读取: %v", readErr)
	}
}

// TestBodyLimitDisabled limit<=0 不包装请求体。
func TestBodyLimitDisabled(t *testing.T) {
	var c config.Config
	c.Limits.MaxRequestBodySize = 0

	var readErr error
	h := BodyLimit(&c)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	}))
	big := bigBody()
	runHandler(h, big)
	if readErr != nil {
		t.Errorf("limit=0 应不限制: %v", readErr)
	}
}
