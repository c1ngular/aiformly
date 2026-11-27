// DutyMgr 服务端入口。
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/app"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/db"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/version"
)

func main() {
	configPath := flag.String("config", "config/app.yaml", "配置文件路径")
	backupOnce := flag.Bool("backup", false, "执行一次数据库备份后退出（供部署脚本升级前快照）")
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

	if *backupOnce {
		handle, err := sql.Open("sqlite", cfg.Database.Path)
		if err != nil {
			log.Fatalf("打开数据库失败: %v", err)
		}
		defer handle.Close()
		if err := db.RunBackup(handle, cfg.Backup); err != nil {
			log.Fatalf("数据库备份失败: %v", err)
		}
		return
	}

	if err := app.Run(cfg); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}
