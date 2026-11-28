// 迁移完成后的守护式收尾（fail-open：失败仅告警，不阻断启动）。
package db

import (
	"database/sql"
	"log"
)

// PostMigrate 在迁移完成后调用：
//  1. users.email / users.phone 唯一索引兜底——存量部署可能已有重复联系方式，
//     若放进纯 SQL 迁移，CREATE UNIQUE INDEX 会失败并阻断启动；
//     改为启动时守护式创建：有重复则跳过并告警，人工清理后下次重启自动重试。
//  2. PRAGMA optimize 更新查询计划统计（自动维护 sqlite_stat1）。
//
// 索引随 .db 文件持久化，创建成功后后续启动为 IF NOT EXISTS 幂等空操作。
func PostMigrate(handle *sql.DB) {
	ensureUserContactUniqueIndexes(handle)
	if _, err := handle.Exec(`PRAGMA optimize`); err != nil {
		log.Printf("PRAGMA optimize 失败: %v", err)
	}
}

func ensureUserContactUniqueIndexes(handle *sql.DB) {
	emailDuplicated := hasRows(handle,
		`SELECT 1 FROM users WHERE email <> ''
		 GROUP BY email COLLATE NOCASE HAVING COUNT(*) > 1 LIMIT 1`)
	if emailDuplicated {
		log.Printf("警告: users 表存在重复邮箱，邮箱唯一索引未生效；请人工清理后重启自动重试")
	} else if _, err := handle.Exec(
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users (email COLLATE NOCASE) WHERE email <> ''`); err != nil {
		log.Printf("创建 users.email 唯一索引失败: %v", err)
	}

	phoneDuplicated := hasRows(handle,
		`SELECT 1 FROM users WHERE phone <> ''
		 GROUP BY phone HAVING COUNT(*) > 1 LIMIT 1`)
	if phoneDuplicated {
		log.Printf("警告: users 表存在重复手机号，手机号唯一索引未生效；请人工清理后重启自动重试")
	} else if _, err := handle.Exec(
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_phone ON users (phone) WHERE phone <> ''`); err != nil {
		log.Printf("创建 users.phone 唯一索引失败: %v", err)
	}
}

func hasRows(handle *sql.DB, query string) bool {
	rows, err := handle.Query(query)
	if err != nil {
		// 查询失败按"无重复"处理并继续尝试建索引（索引创建自身仍会兜底报错）
		return false
	}
	defer rows.Close()
	return rows.Next()
}
