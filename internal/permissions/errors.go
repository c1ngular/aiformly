package permissions

import "fmt"

var errInvalidRole = fmt.Errorf("无效的角色（矩阵仅支持 admin / user）")

func errInvalidCell(key string) error {
	return fmt.Errorf("无效的权限格子: %s", key)
}
