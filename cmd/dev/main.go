// 本地开发调试入口：8443 端口 + 关闭 TLS/重定向，配合 frontend 的 Vite proxy 使用。
// 数据库固定用 /tmp/dutymgr_dev.db，与生产 app.yaml 的路径隔离。
package main

import (
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/app"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func main() {
	cfg, err := config.Load("config/app.yaml")
	if err != nil {
		panic(err)
	}
	cfg.Server.Port = 8443
	cfg.Server.Host = "127.0.0.1"
	cfg.TLS.Enabled = false
	cfg.HTTPRedirect.Enabled = false
	cfg.Database.Path = "/tmp/dutymgr_dev.db"

	if err := app.Run(cfg); err != nil {
		panic(err)
	}
}
