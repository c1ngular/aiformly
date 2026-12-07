package permissions

import "fmt"

// errInvalidRole 角色不存在或不可配置（systemadmin 为代码地板，不入矩阵）。
var errInvalidRole = fmt.Errorf("无效的角色（不存在，或为不可配置的系统管理员）")

func errInvalidCell(key string) error {
	return fmt.Errorf("无效的权限格子: %s", key)
}
