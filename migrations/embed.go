// Package migrations 内嵌 SQL 迁移脚本，供 internal/db 的迁移 runner 使用。
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
