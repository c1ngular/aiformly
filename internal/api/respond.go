// Package api 提供 HTTP 接口处理器。
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// JSON 输出 JSON 响应。
func JSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}

// Error 输出统一错误结构 {"error": "..."}。
func Error(w http.ResponseWriter, status int, message string) {
	JSON(w, status, map[string]string{"error": message})
}

// maxJSONBody JSON 请求体硬上限。全局 body 上限（limits.max_request_body_size）
// 必须容纳最大上传（视频 200MB 级），而 JSON 控制面接口（登录、保存配置、批量 id）
// 用不到 1MiB——不单独收紧，等于允许未认证请求把 256MB JSON 读进内存。
const maxJSONBody = 1 << 20

// Decode 严格解析 JSON 请求体（拒绝未知字段），并按 maxJSONBody 封顶。
func Decode(r *http.Request, dst any) error {
	// w 传 nil：MaxBytesReader 只在 w 实现 requestTooLarger 时通知服务端关闭连接，
	// 这里只需要读超限时返回错误。
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return fmt.Errorf("请求体超过上限（%d 字节）", maxJSONBody)
		}
		return fmt.Errorf("请求体格式错误: %w", err)
	}
	return nil
}

// pathID 解析路径参数 {id} 为 int64。
func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

// currentUser 从 context 取当前用户（会话中间件保证存在）。
func currentUser(r *http.Request) *middleware.User {
	if u := middleware.FromContextUser(r.Context()); u != nil {
		return u
	}
	return &middleware.User{}
}

// boolToInt 布尔转 SQLite 整数。
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// strconvFormatInt int64 转十进制字符串。
func strconvFormatInt(n int64) string {
	return strconv.FormatInt(n, 10)
}

// isUniqueViolation 判断是否 UNIQUE 约束冲突。
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// checkPasswordMinLen 校验密码达到生效的最小长度（按字符数，非字节）。
// minLen 来自 security.password.min_length（config 加载时已补缺省），
// 供本人改密与管理员建号/重置密码统一使用。
func checkPasswordMinLen(password string, minLen int) error {
	if utf8.RuneCountInString(password) < minLen {
		return fmt.Errorf("密码长度至少 %d 位", minLen)
	}
	return nil
}
