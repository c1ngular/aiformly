// DutyMgr 服务端入口。
package main

import (
	"flag"
	"log"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/app"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func main() {
	configPath := flag.String("config", "config/app.yaml", "配置文件路径")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	if err := app.Run(cfg); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}
