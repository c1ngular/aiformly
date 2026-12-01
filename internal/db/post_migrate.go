// 迁移完成后的守护式收尾（fail-open：失败仅告警，不阻断启动）。
package db

import (
	"database/sql"
	"log"
)

// PostMigrate 在迁移完成后调用：执行 PRAGMA optimize 更新查询计划统计
// （自动维护 sqlite_stat1）。
//
// 历史说明：此处曾承载 users.email/phone 唯一索引的 fail-open 兜底
// （存量重复则跳过建索引、人工清理后重启重试）。0020 迁移以「存量去重 +
// 部分唯一索引」替代：重复联系方式在迁移中自动置空保留最早账号，索引强制
// 创建，唯一性不再依赖启动时机，兜底逻辑随之移除。
func PostMigrate(handle *sql.DB) {
	if _, err := handle.Exec(`PRAGMA optimize`); err != nil {
		log.Printf("PRAGMA optimize 失败: %v", err)
	}
}
