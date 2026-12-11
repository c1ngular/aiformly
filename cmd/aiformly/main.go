// AIFormly 服务端入口。
package main

import (
	"flag"
	"fmt"
	"log"

	"github.com/c1ngular/aiformly/internal/app"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/version"
)

func main() {
	configPath := flag.String("config", "config/app.yaml", "配置文件路径")
	backupOnce := flag.Bool("backup", false, "执行一次数据库备份后退出（供部署脚本升级前快照；backup.enabled=false 时不产生任何产物）")
	snapshotOnce := flag.Bool("snapshot", false, "强制执行一次数据库快照后退出（部署/回滚前的升级快照，忽略 backup.enabled）")
	showVersion := flag.Bool("version", false, "打印版本号后退出")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Current())
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	if *backupOnce || *snapshotOnce {
		// 必须走 db.Open：裸 sql.Open 会跳过 busy_timeout/journal_mode/synchronous
		// 等 pragma 与 Ping，VACUUM INTO 面对有并发写入的 WAL 库会直接 SQLITE_BUSY，
		// 部署前快照与每日备份 timer 都依赖这条路径。
		handle, err := db.Open(cfg.Database)
		if err != nil {
			log.Fatalf("打开数据库失败: %v", err)
		}
		defer handle.Close()
		if *snapshotOnce {
			if err := db.RunSnapshot(handle, cfg.Backup); err != nil {
				log.Fatalf("数据库快照失败: %v", err)
			}
			return
		}
		if err := db.RunBackup(handle, cfg.Backup); err != nil {
			log.Fatalf("数据库备份失败: %v", err)
		}
		return
	}

	if err := app.Run(cfg); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}
